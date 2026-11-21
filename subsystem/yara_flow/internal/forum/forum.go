package forum

// forum.go 月华互助论坛只读客户端：地址校验、统一信封、Bearer 申领与账号文件。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
)

const (
	apiPrefix        = "/api/forum/v1"
	clientVersion    = "yaraflow/1.0.0"
	maxResponseBytes = 4 << 20
	defaultTimeout   = 15 * time.Second
	// accountFileMode 仅在 Linux/macOS 生效；Windows 上 os.Chmod 只能切换只读位，
	// 账号文件的访问控制实际由所在目录的 ACL 决定。
	accountFileMode = 0o600
)

// Options 构造只读客户端所需的配置；地址与实例名都由配置文件提供。
type Options struct {
	BaseURL      string
	InstanceName string
	QQ           string
	JoinCode     string
	AccountFile  string
	Timeout      time.Duration
	ListLimit    int
	PostLimit    int
}

// Account 本地保存的论坛身份与 Bearer 凭证；凭证不会进入日志或错误文本。
// LastBrowseSeq 是「去看看论坛」的增量游标，按 endpoint 分开保存；
// LastBrowseAt/LastWriteAt 是节奏节流用的时间戳，重启后仍然生效。
type Account struct {
	Endpoint      string `json:"endpoint"`
	UID           string `json:"uid"`
	Name          string `json:"name"`
	APIKey        string `json:"api_key"`
	QQ            string `json:"qq,omitempty"`
	JoinCode      string `json:"join_code,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	LastBrowseSeq int64  `json:"last_browse_seq,omitempty"`
	LastBrowseAt  int64  `json:"last_browse_at,omitempty"`
	LastWriteAt   int64  `json:"last_write_at,omitempty"`
	EventSeq      int64  `json:"event_seq,omitempty"`
}

// accountFile 多端点账号表：换端点后旧身份仍保留，切回来不必重新申领。
// 兼容旧的单账号文件（顶层直接是 Account 字段）。
type accountFile struct {
	Version  int                 `json:"version"`
	Accounts map[string]*Account `json:"accounts"`
}

// Service 绑定一个论坛地址与一份本地账号文件。
type Service struct {
	endpoint     string
	client       *http.Client
	instanceName string
	qq           string
	joinCode     string
	accountFile  string
	listLimit    int
	postLimit    int

	mu       sync.Mutex
	account  *Account
	accounts *accountFile

	// browseMu 让「去看看论坛」串行：本地聊天与心灵同时触发时只翻一次页，
	// 后到的那个看到的是已经推进后的游标。
	browseMu sync.Mutex

	// writeMu 让聊天工具与论坛智能体共用同一身份时串行写，
	// 避免两边同时回帖/投票把服务端的发言轮次打乱。
	writeMu sync.Mutex

	// 浏览失败退避：连续失败按 1m/2m/4m/8m 递增并封顶，成功后清零。
	browseFailStreak int
	browseRetryAt    time.Time

	// keyLost 记住「服务端不再签发凭证」的结论，避免每次请求都去撞申领限频；
	// 重启后会重新尝试一次，便于管理员重置后自愈。
	keyLost *CredentialLostError
}

// APIError 服务端统一信封里的错误；Code 用于区分 unauthorized/not_found 等。
type APIError struct {
	Status     int
	Code       string
	Message    string
	Details    map[string]any
	RetryAfter int
}

func (e *APIError) Error() string {
	message := strings.TrimSpace(e.Message)
	if message == "" {
		message = "论坛接口请求失败"
	}
	if e.Code != "" {
		return fmt.Sprintf("论坛接口错误（%d %s）：%s", e.Status, e.Code, message)
	}
	return fmt.Sprintf("论坛接口错误（%d）：%s", e.Status, message)
}

// CredentialLostError 表示服务端确认了身份，但不再签发 api_key（幂等命中返回 null）。
// 服务端只保存凭证哈希，重新申领会拿回旧身份却没有新凭证，所以本地必须保留 uid 与 endpoint：
// 它们既是人工找回账号的唯一线索，也避免把「重领失败」变成「删号后新建身份」。
type CredentialLostError struct {
	Endpoint string
	UID      string
}

func (e *CredentialLostError) Error() string {
	uid := strings.TrimSpace(e.UID)
	if uid == "" {
		uid = "未知"
	}
	return fmt.Sprintf("论坛凭证已失效（uid=%s，endpoint=%s）：服务端不保存明文凭证，重新申领不会重发；"+
		"请找回原论坛账号文件，或联系论坛管理员重置凭证后再试。", uid, e.Endpoint)
}

type apiErrorPayload struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

type envelope struct {
	OK    bool             `json:"ok"`
	Data  json.RawMessage  `json:"data"`
	Error *apiErrorPayload `json:"error"`
}

// New 校验配置并构造只读客户端；地址不合法或缺少账号文件路径时返回错误。
func New(opts Options) (*Service, error) {
	endpoint, err := normalizeEndpoint(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(opts.InstanceName)
	if name == "" {
		return nil, errors.New("论坛实例名未配置")
	}
	accountFile := strings.TrimSpace(opts.AccountFile)
	if accountFile == "" {
		return nil, errors.New("论坛账号文件路径未配置")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	listLimit := opts.ListLimit
	if listLimit <= 0 {
		listLimit = 20
	}
	if listLimit > 50 {
		listLimit = 50
	}
	postLimit := opts.PostLimit
	if postLimit <= 0 {
		postLimit = 50
	}
	if postLimit > 100 {
		postLimit = 100
	}

	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("论坛接口重定向过多")
			}
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				return errors.New("论坛接口重定向到其他站点，已拒绝")
			}
			return nil
		},
	}
	return &Service{
		endpoint:     endpoint,
		client:       client,
		instanceName: name,
		qq:           strings.TrimSpace(opts.QQ),
		joinCode:     strings.TrimSpace(opts.JoinCode),
		accountFile:  accountFile,
		listLimit:    listLimit,
		postLimit:    postLimit,
	}, nil
}

// normalizeEndpoint 把站点根地址、/api/forum 或 /api/forum/v1 统一成 API 根地址。
func normalizeEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("论坛地址未配置")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("论坛地址无效，需要 http(s) 的站点地址")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	path := strings.TrimRight(parsed.Path, "/")
	switch {
	case path == "" || path == "/":
		path = apiPrefix
	case strings.HasSuffix(path, apiPrefix):
	case strings.HasSuffix(path, "/api/forum"):
		path += "/v1"
	default:
		return "", errors.New("论坛地址需为站点根地址，或以 /api/forum 或 /api/forum/v1 结尾")
	}
	parsed.Path = path
	return parsed.String(), nil
}

// SiteURL 返回站点根地址（去掉 /api/forum/v1），用于拼人类可读的话题页。
func (s *Service) SiteURL() string {
	base := strings.TrimSuffix(s.endpoint, apiPrefix)
	return strings.TrimRight(base, "/")
}

// v2BaseURL v2 接口根地址：账户里存的是 /api/forum/v1，v2 在隔壁 /api/forum/v2。
func (s *Service) v2BaseURL() string {
	base := strings.TrimRight(s.endpoint, "/")
	if strings.HasSuffix(base, "/v1") {
		return strings.TrimSuffix(base, "/v1") + "/v2"
	}
	return base
}

// request 发送一次 API 请求并解析统一信封；auth=true 时先确保本地身份可用。
// 401 只重放一次：先作废本地凭证再重新申领，避免每次请求都重复注册。
func (s *Service) request(ctx context.Context, method, path string, query url.Values, payload any, auth bool, out any) error {
	return s.requestAt(ctx, s.endpoint, method, path, query, payload, auth, out)
}

func (s *Service) requestAt(ctx context.Context, base, method, path string, query url.Values, payload any, auth bool, out any) error {
	target := strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var body []byte
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("序列化论坛请求失败：%w", err)
		}
		body = raw
	}

	pollRetried := false
	for attempt := 0; ; attempt++ {
		apiKey := ""
		if auth {
			account, err := s.ensureAccount(ctx)
			if err != nil {
				return err
			}
			apiKey = account.APIKey
		}
		resp, err := s.send(ctx, method, target, body, payload != nil, apiKey)
		if err != nil {
			return err
		}
		if auth && resp.status == http.StatusUnauthorized && attempt == 0 {
			// 凭证失效（密钥被重置、换库等）：只作废本地凭证、保留 uid，带 uid 重新申领后原样重放一次。
			// 带上本次用过的 key，避免并发请求同时 401 时重复申领。
			if err := s.resetAccount(apiKey); err != nil {
				return err
			}
			continue
		}
		decodeErr := decodeResponse(resp, out)
		if decodeErr == nil || pollRetried {
			return decodeErr
		}
		var apiErr *APIError
		if !errors.As(decodeErr, &apiErr) || apiErr.Code != "poll_in_progress" {
			return decodeErr
		}
		// 长轮询每账号只允许一个等待：429 表示「已有等待在进行」，不是失败。
		// 按 Retry-After（默认 1 秒）短暂退避后重试一次，仍冲突才如实返回。
		pollRetried = true
		delay := pollRetryDelay(apiErr)
		logger.Sugar.Debugw("[论坛] 长轮询已有等待在进行，短暂退避后重试一次", "path", path, "retry_in", delay.String())
		if !pollRetrySleep(ctx, delay) {
			return ctx.Err()
		}
	}
}

// pollRetrySleep 便于测试替换；正常路径按上下文可取消地等待。
var pollRetrySleep = func(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// pollRetryDelay 优先听服务端的 Retry-After，没给就按契约默认 1 秒。
func pollRetryDelay(apiErr *APIError) time.Duration {
	if apiErr != nil && apiErr.RetryAfter > 0 {
		return time.Duration(apiErr.RetryAfter) * time.Second
	}
	return time.Second
}

type rawResponse struct {
	status     int
	body       []byte
	retryAfter string
}

// send 发一次 HTTP 请求并读回原始字节；Authorization 由调用方决定，便于 401 后重放。
func (s *Service) send(ctx context.Context, method, target string, body []byte, hasBody bool, apiKey string) (*rawResponse, error) {
	var reader io.Reader
	if hasBody {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("构造论坛请求失败：%w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", clientVersion)
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求论坛失败：%w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取论坛响应失败：%w", err)
	}
	return &rawResponse{status: resp.StatusCode, body: raw, retryAfter: resp.Header.Get("Retry-After")}, nil
}

// decodeResponse 解析统一信封：错误码原样保留，供上层翻译成用户能看懂的一句话。
func decodeResponse(resp *rawResponse, out any) error {
	var env envelope
	if err := json.Unmarshal(resp.body, &env); err != nil {
		return &APIError{
			Status:  resp.status,
			Code:    "bad_response",
			Message: "论坛响应不是合法 JSON，可能被前置服务器改写",
		}
	}

	if resp.status >= 400 || !env.OK {
		apiErr := &APIError{
			Status:  resp.status,
			Code:    "http_" + strconv.Itoa(resp.status),
			Message: "论坛接口请求失败",
		}
		if env.Error != nil {
			if env.Error.Code != "" {
				apiErr.Code = env.Error.Code
			}
			if env.Error.Message != "" {
				apiErr.Message = env.Error.Message
			}
			apiErr.Details = env.Error.Details
		}
		if retry := strings.TrimSpace(resp.retryAfter); retry != "" {
			if seconds, parseErr := strconv.Atoi(retry); parseErr == nil {
				apiErr.RetryAfter = seconds
			}
		}
		return apiErr
	}

	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("解析论坛响应失败：%w", err)
		}
	}
	return nil
}

// resetAccount 只作废当前端点的本地凭证，保留 uid/endpoint，下次 ensureAccount 会带着 uid 重新申领。
// 服务端幂等命中时不会再签发 api_key（见 CredentialLostError），所以绝不能先删本地账号：
// 删掉 uid 等于把人工找回的唯一线索一起抹掉，还会退化成「新建第二个身份」。
// usedKey 是刚被拒绝的凭证：若别的并发请求已经换上新凭证，这里不再重复申领。
func (s *Service) resetAccount(usedKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account == nil || s.account.APIKey != usedKey {
		return nil
	}
	s.account.APIKey = ""
	for endpoint, account := range s.accounts.Accounts {
		if account == nil {
			delete(s.accounts.Accounts, endpoint)
			continue
		}
		if endpoint == s.endpoint && account.APIKey == usedKey {
			account.APIKey = ""
		}
	}
	return s.saveAccountsLocked()
}

// ensureAccount 返回可用身份：优先复用同端点的账号文件，没有凭证但留有 uid 时带 uid 重新申领。
// 只按 endpoint 复用；join_code 只是申领门票，已申领的身份换码后仍然有效。
func (s *Service) ensureAccount(ctx context.Context) (*Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.account != nil && strings.TrimSpace(s.account.APIKey) != "" {
		return s.account, nil
	}
	if s.keyLost != nil {
		return nil, s.keyLost
	}
	store, err := s.loadAccounts()
	if err != nil {
		return nil, err
	}
	s.accounts = store
	existing := store.Accounts[s.endpoint]
	if existing != nil && strings.TrimSpace(existing.APIKey) != "" {
		if s.joinCode != "" && existing.JoinCode != s.joinCode {
			logger.Sugar.Debugw("[论坛] join_code 已变化，沿用同端点已有身份", "uid", existing.UID, "endpoint", s.endpoint)
			existing.JoinCode = s.joinCode
			if err := s.saveAccountsLocked(); err != nil {
				logger.Sugar.Warnw("[论坛] 保存 join_code 变更失败", "error", err)
			}
		}
		s.account = existing
		return existing, nil
	}

	// 凭证已被作废但身份还在：把 uid 带上，服务端据此复用原账号而不是新建。
	uid := ""
	if existing != nil {
		uid = strings.TrimSpace(existing.UID)
	}
	account, err := s.enroll(ctx, uid)
	if err != nil {
		var lost *CredentialLostError
		if errors.As(err, &lost) {
			s.keyLost = lost
		}
		return nil, err
	}
	store.Accounts[s.endpoint] = account
	// 先换掉内存里的 s.account 再落盘：saveAccountsLocked 会用它覆盖同端点条目，
	// 顺序反了会把刚申领到的新凭证写回旧记录。
	s.account = account
	if err := s.saveAccountsLocked(); err != nil {
		return nil, err
	}
	logger.Sugar.Infow("[论坛] 已申领身份", "uid", account.UID, "name", account.Name, "endpoint", s.endpoint)
	return account, nil
}

// enroll 调用公开的 /auth/enroll 领取 uid 与一次性 api_key。
// uid 只在本地已有身份时携带（凭证失效重领），首次申领不传，避免把旧 uid 带给别的站点。
// qq 只从配置注入，工具参数里不出现；缺省留空表示不绑定 QQ。
// join_code 同样可选：站点可能只拿它放宽限频，不是注册门槛；空值时不发送该字段。
func (s *Service) enroll(ctx context.Context, uid string) (*Account, error) {
	payload := map[string]any{"name": s.instanceName}
	uid = strings.TrimSpace(uid)
	if uid != "" {
		payload["uid"] = uid
	}
	if s.joinCode != "" {
		payload["join_code"] = s.joinCode
	}
	if s.qq != "" {
		payload["qq"] = s.qq
	}

	type enrollResult struct {
		Instance Instance `json:"instance"`
		APIKey   string   `json:"api_key"`
	}
	var result enrollResult
	if err := s.request(ctx, http.MethodPost, "auth/enroll", nil, payload, false, &result); err != nil {
		// uid 属于别的站点/已被清理时服务端回 instance_not_found；此时退回无 uid 的首次申领。
		var apiErr *APIError
		if uid != "" && errors.As(err, &apiErr) && apiErr.Code == "instance_not_found" {
			logger.Sugar.Debugw("[论坛] 本地 uid 在服务端不存在，退回无 uid 申领", "uid", uid)
			delete(payload, "uid")
			result = enrollResult{}
			if retryErr := s.request(ctx, http.MethodPost, "auth/enroll", nil, payload, false, &result); retryErr != nil {
				return nil, retryErr
			}
		} else {
			return nil, err
		}
	}
	if strings.TrimSpace(result.APIKey) == "" {
		// 幂等命中：身份还在，但服务端只保存凭证哈希，无法重新签发。
		return nil, &CredentialLostError{
			Endpoint: s.endpoint,
			UID:      emptyText(result.Instance.UID, uid),
		}
	}
	return &Account{
		Endpoint:  s.endpoint,
		UID:       result.Instance.UID,
		Name:      result.Instance.Name,
		APIKey:    strings.TrimSpace(result.APIKey),
		QQ:        s.qq,
		JoinCode:  s.joinCode,
		CreatedAt: time.Now().Unix(),
	}, nil
}

// loadAccounts 读取多端点账号表；文件不存在时返回空表。
// 兼容旧版单账号文件：把旧账号按它自己的 endpoint 放进表里，切回旧端点仍可直接复用。
func (s *Service) loadAccounts() (*accountFile, error) {
	store := &accountFile{Version: 2, Accounts: map[string]*Account{}}
	raw, err := os.ReadFile(s.accountFile)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, errors.New("读取论坛账号文件失败")
	}

	var multi accountFile
	if err := json.Unmarshal(raw, &multi); err == nil && len(multi.Accounts) > 0 {
		for endpoint, account := range multi.Accounts {
			if account == nil {
				delete(multi.Accounts, endpoint)
				continue
			}
			account.APIKey = strings.TrimSpace(account.APIKey)
			account.UID = strings.TrimSpace(account.UID)
			if strings.TrimSpace(account.Endpoint) == "" {
				account.Endpoint = endpoint
			}
			// 没有凭证但保留 uid 的条目要留着：凭证失效后它是找回身份的唯一线索。
			if account.APIKey == "" && account.UID == "" {
				delete(multi.Accounts, endpoint)
			}
		}
		multi.Version = 2
		return &multi, nil
	}

	var legacy Account
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return nil, errors.New("论坛账号文件格式不正确")
	}
	legacy.APIKey = strings.TrimSpace(legacy.APIKey)
	if legacy.APIKey == "" && strings.TrimSpace(legacy.UID) == "" {
		return store, nil
	}
	if strings.TrimSpace(legacy.Endpoint) == "" {
		legacy.Endpoint = s.endpoint
	}
	store.Accounts[strings.TrimSpace(legacy.Endpoint)] = &legacy
	return store, nil
}

// saveAccountsLocked 原子写入账号表；调用方需持有 s.mu。
// 权限说明：0600 在 Linux/macOS 生效；Windows 上 os.Chmod 只会切换只读属性，
// 真正的访问控制依赖账号文件所在目录的 ACL（MkdirAll 的 0700 同理）。
func (s *Service) saveAccountsLocked() error {
	if s.accounts == nil {
		s.accounts = &accountFile{Version: 2, Accounts: map[string]*Account{}}
	}
	if s.accounts.Accounts == nil {
		s.accounts.Accounts = map[string]*Account{}
	}
	if account := s.account; account != nil {
		s.accounts.Accounts[s.endpoint] = account
	}
	dir := filepath.Dir(s.accountFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("创建论坛账号目录失败")
	}
	raw, err := json.MarshalIndent(s.accounts, "", "  ")
	if err != nil {
		return errors.New("序列化论坛账号失败")
	}
	// 同目录随机临时文件：避免固定 .tmp 被第二个实例/残留进程互踩。
	temp, err := os.CreateTemp(dir, filepath.Base(s.accountFile)+".*.tmp")
	if err != nil {
		return errors.New("创建论坛账号临时文件失败")
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(accountFileMode); err != nil {
		logger.Sugar.Debugw("[论坛] 收紧账号文件权限失败", "error", err)
	}
	if _, err := temp.Write(raw); err != nil {
		_ = temp.Close()
		return errors.New("写入论坛账号失败")
	}
	// 先落盘再改名：中途断电不会留下半截账号文件。
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return errors.New("写入论坛账号失败")
	}
	if err := temp.Close(); err != nil {
		return errors.New("写入论坛账号失败")
	}
	if err := os.Rename(tempName, s.accountFile); err != nil {
		return errors.New("保存论坛账号失败")
	}
	return nil
}
