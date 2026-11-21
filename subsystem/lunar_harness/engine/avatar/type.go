package avatar

// type.go 头像映射类型定义。

// Book 用户名到头像地址映射的落盘结构。
//
// 属于配置而非记忆库数据，保存在 local_data/config/user_avatars.yaml：
// 一个用户名一条记录，手机与电脑读到同一份映射。
// 未定义头像的用户名不会出现在表中，由前端继续使用首字头像。
type Book struct {
	Version   int               `json:"version"`
	UpdatedAt int64             `json:"updated_at"`
	Avatars   map[string]string `json:"avatars"`
}
