module YaraFlow

go 1.26

require (
	YaraFlow/internal/browser v0.0.0-00010101000000-000000000000
	YaraFlow/internal/bus v0.0.0-00010101000000-000000000000
	YaraFlow/internal/dedupe v0.0.0-00010101000000-000000000000
	YaraFlow/internal/hook v0.0.0-00010101000000-000000000000
	YaraFlow/internal/knowledge v0.0.0-00010101000000-000000000000
	YaraFlow/internal/logger v0.0.0-00010101000000-000000000000
	YaraFlow/internal/metrics v0.0.0-00010101000000-000000000000
	YaraFlow/internal/monitor v0.0.0-00010101000000-000000000000
	YaraFlow/internal/personality v0.0.0-00010101000000-000000000000
	YaraFlow/internal/platform v0.0.0-00010101000000-000000000000
	YaraFlow/internal/pool v0.0.0-00010101000000-000000000000
	YaraFlow/internal/search v0.0.0-00010101000000-000000000000
	YaraFlow/internal/tracing v0.0.0-00010101000000-000000000000
	github.com/chromedp/cdproto v0.0.0-20260714215040-dc233986426f
	github.com/chromedp/chromedp v0.16.0
	github.com/dop251/goja v0.0.0-20260311135729-065cd970411c
	github.com/dop251/goja_nodejs v0.0.0-20260212111938-1f56ff5bcf14
	github.com/fogfish/hnsw v0.0.5
	github.com/fsnotify/fsnotify v1.7.0
	github.com/go-ole/go-ole v1.3.0
	github.com/gorilla/websocket v1.5.3
	github.com/kshard/vector v0.1.1
	github.com/mark3labs/mcp-go v1.1.0
	github.com/mattn/go-sqlite3 v1.14.44
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e
	github.com/spf13/viper v1.18.2
	github.com/webview/webview_go v0.0.0-20240831120633-6173450d4dd6
	go.uber.org/zap v1.26.0
)

require (
	github.com/bits-and-blooms/bitset v1.13.0 // indirect
	github.com/chewxy/math32 v1.10.1 // indirect
	github.com/chromedp/sysutil v1.1.0 // indirect
	github.com/fogfish/faults v0.2.0 // indirect
	github.com/fogfish/golem/pure v0.10.1 // indirect
	github.com/fogfish/guid/v2 v2.0.4 // indirect
	github.com/go-json-experiment/json v0.0.0-20260623181947-01eb4420fa68 // indirect
	github.com/gobwas/httphead v0.1.0 // indirect
	github.com/gobwas/pool v0.2.1 // indirect
	github.com/gobwas/ws v1.4.0 // indirect
	github.com/google/jsonschema-go v0.4.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/kelindar/binary v1.0.19 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
)

require (
	github.com/dlclark/regexp2 v1.11.4 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/google/pprof v0.0.0-20240727154555-813a5fbdbec8 // indirect
	github.com/hashicorp/hcl v1.0.0 // indirect
	github.com/magiconair/properties v1.8.7 // indirect
	github.com/mitchellh/mapstructure v1.5.0
	github.com/pelletier/go-toml/v2 v2.1.0
	github.com/sagikazarmark/locafero v0.4.0 // indirect
	github.com/sagikazarmark/slog-shim v0.1.0 // indirect
	github.com/sourcegraph/conc v0.3.0 // indirect
	github.com/spf13/afero v1.11.0 // indirect
	github.com/spf13/cast v1.7.1 // indirect
	github.com/spf13/pflag v1.0.5 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	go.uber.org/multierr v1.10.0 // indirect
	golang.org/x/exp v0.0.0-20251023183803-a4bb9ffd2546 // indirect
	golang.org/x/image v0.42.0
	golang.org/x/net v0.55.0 // indirect
	golang.org/x/sys v0.47.0
	golang.org/x/text v0.38.0
	gopkg.in/ini.v1 v1.67.0 // indirect
	gopkg.in/yaml.v3 v3.0.1
)

replace (
	YaraFlow/internal/browser => ./internal/browser
	YaraFlow/internal/bus => ./internal/bus
	YaraFlow/internal/dedupe => ./internal/dedupe
	YaraFlow/internal/hook => ./internal/hook
	YaraFlow/internal/knowledge => ./internal/knowledge
	YaraFlow/internal/logger => ./internal/logger
	YaraFlow/internal/metrics => ./internal/metrics
	YaraFlow/internal/monitor => ./internal/monitor
	YaraFlow/internal/personality => ./internal/personality
	YaraFlow/internal/platform => ./internal/platform
	YaraFlow/internal/pool => ./internal/pool
	YaraFlow/internal/search => ./internal/search
	YaraFlow/internal/tracing => ./internal/tracing
)
