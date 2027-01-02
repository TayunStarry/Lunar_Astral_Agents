package dbadmin

// type.go 独立数据库管理模块的类型定义。
//
// 该包不依赖 engine/library：数据库窗口与资源库文件预览是两套独立界面，
// 读、写、SQL 分类都在本包内完成。

// DatabaseFile database/ 目录下的一个数据库文件。
type DatabaseFile struct {
	// Name 文件名
	Name string `json:"name"`
	// Path 相对 LocalDir 的路径（database/db/xxx.db）
	Path string `json:"path"`
	// Size 文件字节数
	Size int64 `json:"size"`
	// MTime 修改时间（Unix 秒）
	MTime int64 `json:"mtime"`
	// Tables 表数量
	Tables int `json:"tables"`
	// Views 视图数量
	Views int `json:"views"`
	// Error 读取表数量失败时的说明（文件仍列出）
	Error string `json:"error,omitempty"`
}

// Table 一张表或视图。
type Table struct {
	// Name 名称
	Name string `json:"name"`
	// Type table / view
	Type string `json:"type"`
}

// Column 表的一列。
type Column struct {
	// Name 列名
	Name string `json:"name"`
	// Type 声明类型
	Type string `json:"type"`
	// NotNull 是否非空
	NotNull bool `json:"not_null"`
	// PK 是否主键
	PK bool `json:"pk"`
	// PKOrder 复合主键中的顺序（1 开始；0 表示非主键）
	PKOrder int `json:"pk_order,omitempty"`
	// Default 默认值表达式
	Default string `json:"default,omitempty"`
	// Generated 是否为生成列（含虚拟/存储生成列）
	Generated bool `json:"generated,omitempty"`
	// Hidden 是否为隐藏列（虚拟表等）
	Hidden bool `json:"hidden,omitempty"`
}

// TableSchema 单表结构。
type TableSchema struct {
	// Table 表或视图
	Table Table `json:"table"`
	// Columns 列结构
	Columns []Column `json:"columns"`
	// KeyColumns 行定位键：显式主键列，或没有主键时的 rowid
	KeyColumns []string `json:"key_columns,omitempty"`
	// RowIDKey 键是否为 SQLite 隐式 rowid
	RowIDKey bool `json:"rowid_key,omitempty"`
	// WithoutRowID 表是否声明了 WITHOUT ROWID
	WithoutRowID bool `json:"without_rowid,omitempty"`
	// Writable 当前表是否允许行级写操作（视图、无键表为 false）
	Writable bool `json:"writable"`
}

// RowsResult 一页行数据。
type RowsResult struct {
	// Columns 展示列名（与 Rows 对齐；不包含隐式 rowid）
	Columns []string `json:"columns"`
	// Rows 行数据
	Rows [][]any `json:"rows"`
	// Keys 每行的定位键（与 Rows 对齐；视图为空）
	Keys []map[string]any `json:"keys,omitempty"`
	// Total 总行数
	Total int `json:"total"`
	// Offset 当前偏移
	Offset int `json:"offset"`
	// Limit 当前每页条数
	Limit int `json:"limit"`
	// Sort 当前排序列
	Sort string `json:"sort,omitempty"`
	// Order 当前排序方向
	Order string `json:"order,omitempty"`
}

// RowRequest 行级写请求（新增 / 更新 / 删除共用）。
type RowRequest struct {
	// Path 数据库路径
	Path string `json:"path"`
	// Table 表名
	Table string `json:"table"`
	// Values 新增或更新的列值
	Values map[string]any `json:"values,omitempty"`
	// Keys 更新 / 删除的行定位键
	Keys map[string]any `json:"keys,omitempty"`
}

// QueryRequest 执行一条 SQL 的请求。
type QueryRequest struct {
	// Path 数据库路径
	Path string `json:"path"`
	// SQL 语句
	SQL string `json:"sql"`
}

// QueryResult 一条 SQL 的执行结果。
type QueryResult struct {
	// Kind read / write
	Kind string `json:"kind"`
	// Columns 查询结果列
	Columns []string `json:"columns,omitempty"`
	// Rows 查询结果行
	Rows [][]any `json:"rows,omitempty"`
	// RowCount 返回行数
	RowCount int `json:"row_count,omitempty"`
	// Truncated 是否因行数上限截断
	Truncated bool `json:"truncated,omitempty"`
	// Affected 写操作影响行数
	Affected int64 `json:"affected,omitempty"`
	// LastInsertID 新增行的 rowid（可用时）
	LastInsertID int64 `json:"last_insert_id,omitempty"`
	// ElapsedMS 执行耗时（毫秒）
	ElapsedMS int64 `json:"elapsed_ms"`
}

// DatabaseListResponse 数据库文件列表响应。
type DatabaseListResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Files 数据库文件
	Files []DatabaseFile `json:"files,omitempty"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// TablesResponse 表 / 视图列表响应。
type TablesResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Tables 表与视图
	Tables []Table `json:"tables,omitempty"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// SchemaResponse 单表结构响应。
type SchemaResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Schema 表结构
	Schema TableSchema `json:"schema"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// SchemasResponse 全库表结构响应（自然语言生成 SQL 时作为上下文）。
type SchemasResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Schemas 全部表结构
	Schemas []TableSchema `json:"schemas,omitempty"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// RowsResponse 行数据响应。
type RowsResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Table 表名
	Table string `json:"table,omitempty"`
	// Result 行数据
	Result RowsResult `json:"result"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// MutationResponse 行级写操作响应。
type MutationResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Table 表名
	Table string `json:"table,omitempty"`
	// Affected 影响行数
	Affected int64 `json:"affected"`
	// LastInsertID 新增行 rowid（可用时）
	LastInsertID int64 `json:"last_insert_id,omitempty"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}

// QueryAPIResponse SQL 执行响应。
type QueryAPIResponse struct {
	// OK 是否成功
	OK bool `json:"ok"`
	// Path 数据库路径
	Path string `json:"path,omitempty"`
	// Result 执行结果
	Result QueryResult `json:"result"`
	// Error 失败原因
	Error string `json:"error,omitempty"`
}
