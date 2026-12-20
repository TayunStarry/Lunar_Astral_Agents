module LunarSubsystem/LunarHarness

go 1.26.2

replace LunarSubsystem/SelenodeRuntime => ../selenode_runtime

require (
	LunarSubsystem/SelenodeRuntime v0.0.0
	github.com/auuunya/go-element v1.0.1
	github.com/chai2010/webp v1.4.0
	github.com/disintegration/imaging v1.6.2
	github.com/gorilla/websocket v1.5.3
	github.com/kbinani/screenshot v0.0.0-20250624051815-089614a94018
	github.com/lxn/win v0.0.0-20210218163916-a377121e959e
	github.com/mattn/go-sqlite3 v1.14.44
	github.com/webview/webview_go v0.0.0-20240831120633-6173450d4dd6
	golang.org/x/image v0.0.0-20211028202545-6944b10bf410
	golang.org/x/sys v0.47.0
	golang.org/x/term v0.37.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/gdamore/encoding v1.0.1 // indirect
	github.com/gdamore/tcell/v2 v2.13.10 // indirect
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e // indirect
)

require (
	LunarSubsystem/AssetsEmbed v0.0.0
	LunarSubsystem/AstralDeck v0.0.0
	github.com/clipperhouse/stringish v0.1.1 // indirect
	github.com/clipperhouse/uax29/v2 v2.5.0 // indirect
	github.com/gen2brain/shm v0.1.0 // indirect
	github.com/godbus/dbus/v5 v5.1.0 // indirect
	github.com/jezek/xgb v1.1.1 // indirect
	github.com/lucasb-eyer/go-colorful v1.3.0 // indirect
	github.com/mattn/go-runewidth v0.0.19 // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	golang.org/x/text v0.31.0 // indirect
)

replace LunarSubsystem/AssetsEmbed => ../assets_embed

replace LunarSubsystem/AstralDeck => ../astral_deck
