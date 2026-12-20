// Package backend defines the client-side backend boundary for Astral Deck.
// The TUI only talks to this interface; live data can come from the embedded
// demo engine or a deck/v1 gateway.
package backend

import (
	"context"

	"LunarSubsystem/AstralDeck/internal/contract"
)

type Backend interface {
	Snapshot(ctx context.Context) (contract.Snapshot, error)
	LatestSeq(ctx context.Context) (uint64, error)
	QueryLogs(ctx context.Context, q contract.LogQuery) (contract.LogQueryResult, error)
	StartExport(ctx context.Context, spec contract.ExportSpec) (contract.ExportJob, error)
	ListExports(ctx context.Context) ([]contract.ExportJob, error)
	CancelExport(ctx context.Context, id string) error
	PreviewConfig(ctx context.Context, drafts map[string]any) (contract.ConfigPreview, error)
	ApplyConfig(ctx context.Context, drafts map[string]any) (contract.ConfigApplyResult, error)
	Action(ctx context.Context, req contract.ActionRequest) (contract.ActionResult, error)
	Close() error
}
