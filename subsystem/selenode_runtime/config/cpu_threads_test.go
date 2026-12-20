package config

import "testing"

func TestDefaultCPUThreadsFor(t *testing.T) {
	cases := []struct {
		logical int
		want    int
	}{
		{0, 1},
		{1, 1},
		{2, 1},
		{3, 1},
		{4, 2},
		{6, 3},
		{8, 4},
		{12, 6},
		{16, 8},
		{32, 16},
	}
	for _, tc := range cases {
		if got := defaultCPUThreadsFor(tc.logical); got != tc.want {
			t.Fatalf("defaultCPUThreadsFor(%d) = %d, want %d", tc.logical, got, tc.want)
		}
	}
	if got := DefaultCPUThreads(); got < 1 {
		t.Fatalf("DefaultCPUThreads() = %d, must be >= 1", got)
	}
}

func TestValidateFillsDynamicCPUThreads(t *testing.T) {
	want := DefaultCPUThreads()
	tool := Model{Kind: KindTool, Slot: SlotCPUTool, Model: "./tool.gguf"}
	if err := validate(&tool); err != nil {
		t.Fatal(err)
	}
	if tool.Threads != want {
		t.Fatalf("tool threads = %d, want dynamic default %d", tool.Threads, want)
	}
	align := Model{Kind: KindAlign, Slot: SlotCPUAlign, Model: "./aligner.gguf"}
	if err := validate(&align); err != nil {
		t.Fatal(err)
	}
	if align.Threads != want {
		t.Fatalf("align threads = %d, want dynamic default %d", align.Threads, want)
	}
	explicit := Model{Kind: KindTool, Slot: SlotCPUTool, Model: "./tool.gguf", Threads: 3}
	if err := validate(&explicit); err != nil {
		t.Fatal(err)
	}
	if explicit.Threads != 3 {
		t.Fatalf("explicit threads = %d, want 3", explicit.Threads)
	}
}