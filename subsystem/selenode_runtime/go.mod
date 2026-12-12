module LunarSubsystem/SelenodeRuntime

go 1.26.0

require (
	LunarSubsystem/AssetsEmbed v0.0.0
	golang.org/x/sys v0.47.0
	gopkg.in/yaml.v3 v3.0.1
)

require github.com/mattn/go-sqlite3 v1.14.44

replace LunarSubsystem/AssetsEmbed => ../assets_embed
