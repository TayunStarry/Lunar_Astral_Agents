package protocolwire

// variable.go 一次性装配状态。

import "sync"

// once 保证 Wire 的注册只生效一次。
var once sync.Once
