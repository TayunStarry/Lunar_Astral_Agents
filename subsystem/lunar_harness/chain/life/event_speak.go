package life

// event_speak.go 随口说一句：载入月华人设、刚刚做过的事与当前时间，构造一句发言。
//
// 模型可以选择两种投递方式：
//   - frontend：以月华名义推送到前端，并写入近期记忆；
//   - bridge：调度通讯桥接智能体，发给随机白名单群友或群聊，同时写入近期记忆。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type speakEvent struct{ params eventParams }

func newSpeakEvent() Event { return &speakEvent{params: paramsOf("speak")} }

func (e *speakEvent) ID() string       { return "speak" }
func (e *speakEvent) DailyQuota() int  { return e.params.Quota }
func (e *speakEvent) NewRun() EventRun { return &speakRun{} }

type speakRunData struct {
	Text     string `json:"text,omitempty"`
	Channel  string `json:"channel,omitempty"`
	Activity string `json:"activity,omitempty"`
}

type speakRun struct {
	data speakRunData
}

func (r *speakRun) Start(context.Context, Env) error { return nil }

func (r *speakRun) Next(ctx context.Context, env Env) (EventStep, error) {
	result, err := speakHook(ctx, SpeakRequest{
		Now: env.Now, Mood: env.MoodLabel, Records: recordsOf(env),
	})
	if err != nil {
		return EventStep{}, err
	}
	text := strings.TrimSpace(result.Text)
	if text == "" {
		return EventStep{}, skip("这次没想出要说什么")
	}
	r.data.Text = text
	channel := strings.ToLower(strings.TrimSpace(result.Channel))
	if channel != SpeakChannelBridge {
		channel = SpeakChannelFrontend
	}
	r.data.Channel = channel

	if channel == SpeakChannelBridge {
		detail, activityText, err := speakViaBridge(text)
		if err != nil {
			return EventStep{}, err
		}
		r.data.Activity = activityText
		return EventStep{Done: true, Record: activityText, Detail: detail}, nil
	}

	pushUtteranceHook(text)
	r.data.Activity = "月华刚刚随口说了句话"
	return EventStep{Done: true, Record: r.data.Activity, Detail: "已推送到前端"}, nil
}

// speakViaBridge 交给通讯桥接智能体投递；没有白名单目标时降级为前端推送。
func speakViaBridge(text string) (detail, activityText string, err error) {
	target, ok := whitelistTargetHook()
	if !ok {
		pushUtteranceHook(text)
		return "没有可用的白名单目标，已改为推送到前端", "月华刚刚随口说了句话", nil
	}
	kind := "群"
	if target.Kind == "user" {
		kind = "好友"
	}
	instruction := fmt.Sprintf("以月华的名义，给%s「%s」(%d) 发送这句话：%s", kind, target.Name, target.ID, text)
	report, sendErr := bridgeSendHook(instruction)
	if sendErr != nil {
		return "", "", fmt.Errorf("通讯桥接发送失败: %w", sendErr)
	}
	recordUtteranceHook(text)
	activityText = fmt.Sprintf("月华刚刚给%s「%s」发了句话", kind, target.Name)
	return report, activityText, nil
}

func (r *speakRun) ActivityText() string { return strings.TrimSpace(r.data.Activity) }

func (r *speakRun) Snapshot() json.RawMessage {
	raw, _ := json.Marshal(r.data)
	return raw
}

func (r *speakRun) Restore(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, &r.data)
}
