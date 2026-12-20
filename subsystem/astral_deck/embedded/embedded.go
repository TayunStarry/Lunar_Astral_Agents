// Package embedded exposes the Astral Deck terminal console for in-process use by
// Lunar_Harness. Internal packages stay private; host code implements the
// exported Backend aliases and hands them to Run.
package embedded

import (
	"context"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
	"LunarSubsystem/AstralDeck/internal/logcore"
	"LunarSubsystem/AstralDeck/internal/ui"
)

type Backend = backend.Backend
type Snapshot = contract.Snapshot
type Capabilities = contract.Capabilities
type ServiceHealth = contract.ServiceHealth
type Metrics = contract.Metrics
type RunRecord = contract.Run
type Step = contract.Step
type ModelSlot = contract.ModelSlot
type KVSummary = contract.KVSummary
type KVOwner = contract.KVOwner
type KVModel = contract.KVModel
type ProxyStatus = contract.ProxyStatus
type NetworkStatus = contract.NetworkStatus
type DesktopSecurity = contract.DesktopSecurity
type TurnTrace = contract.TurnTrace
type ToolCallTrace = contract.ToolCallTrace
type TraceSummary = contract.TraceSummary
type TaskProgress = contract.TaskProgress
type Change = contract.Change
type AgentState = contract.AgentState
type ConfigEntry = contract.ConfigEntry
type LogStorageStatus = contract.LogStorageStatus
type LogEvent = contract.LogEvent

const (
	LevelTrace = contract.LevelTrace
	LevelDebug = contract.LevelDebug
	LevelInfo  = contract.LevelInfo
	LevelWarn  = contract.LevelWarn
	LevelError = contract.LevelError
	LevelFatal = contract.LevelFatal
)

type LogBucket = contract.LogBucket
type LogQuery = contract.LogQuery
type LogQueryResult = contract.LogQueryResult
type ExportSpec = contract.ExportSpec
type ExportJob = contract.ExportJob
type ConfigChange = contract.ConfigChange
type ConfigPreview = contract.ConfigPreview
type ConfigApplyResult = contract.ConfigApplyResult
type ActionRequest = contract.ActionRequest
type ActionResult = contract.ActionResult

type Store = logcore.Store
type PersistOptions = logcore.PersistOptions
type PersistenceInfo = logcore.PersistenceInfo
type ExportManager = logcore.ExportManager

func NewStore() *Store { return logcore.NewStore() }

func NewPersistentStore(opts PersistOptions) (*Store, error) {
	return logcore.NewPersistentStore(opts)
}

func NewExportManager(store *Store, dir string, snapshot func() *Snapshot) *ExportManager {
	return logcore.NewExportManager(store, dir, snapshot)
}

func DefaultExportDir() string { return backend.DefaultExportDir() }

// Options controls the embedded terminal presentation.
type Options struct {
	NoColor       bool
	ASCII         bool
	NoMouse       bool
	ReducedMotion bool
	ExportDir     string
}

// Run starts the full-screen Astral Deck console and blocks until the user exits.
func Run(ctx context.Context, be Backend, opts Options) error {
	th := ui.NewTheme(opts.NoColor, opts.ASCII)
	th.NoMouse = opts.NoMouse
	th.ReducedMotion = opts.ReducedMotion
	app := ui.NewApp(be, th, opts.ExportDir)
	return app.RunContext(ctx)
}
