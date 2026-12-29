package adaptive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecommendTierAndBottleneck(t *testing.T) {
	if got := RecommendTier(8 * giB); got != ModeEco {
		t.Fatalf("8 GiB -> %s, want eco", got)
	}
	if got := RecommendTier(16 * giB); got != ModeBalanced {
		t.Fatalf("16 GiB -> %s, want balanced", got)
	}
	if got := RecommendTier(32 * giB); got != ModePerformance {
		t.Fatalf("32 GiB -> %s, want performance", got)
	}

	// 32 GiB host but Docker Desktop VM starved at 2 GiB -> effective 2 GiB (Eco) + bottleneck notice
	hw := ComputeHardware(32*giB, 12, 2*giB, 4, "Docker Desktop")
	st := Evaluate(ModeAuto, hw)
	if st.ResolvedTier != ModeEco {
		t.Fatalf("expected ModeEco when Docker VM capped at 2 GiB, got %s", st.ResolvedTier)
	}
	if hw.BottleneckNotice == "" {
		t.Fatalf("expected bottleneck warning when 32 GiB host has 2 GiB Docker VM")
	}
}

func TestApplyToCoreFilesPreservesUserSettings(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("DAMP_TLD=lab\nMYSQL_MEMORY_LIMIT=384m\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hw := ComputeHardware(8*giB, 4, 8*giB, 4, "OrbStack")
	st := Evaluate(ModeEco, hw)
	if err := ApplyToCoreFiles(dir, st); err != nil {
		t.Fatalf("ApplyToCoreFiles error: %v", err)
	}

	envRaw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	envStr := string(envRaw)
	if !strings.Contains(envStr, "DAMP_TLD=lab") {
		t.Fatalf("expected custom DAMP_TLD=lab preserved:\n%s", envStr)
	}
	if !strings.Contains(envStr, "MYSQL_MEMORY_LIMIT=256m") || !strings.Contains(envStr, "DAMP_RESTART_POLICY=no") {
		t.Fatalf("expected Eco limits written to .env:\n%s", envStr)
	}

	cnfRaw, err := os.ReadFile(filepath.Join(dir, "mysql", "low-memory.cnf"))
	if err != nil {
		t.Fatalf("expected mysql/low-memory.cnf generated: %v", err)
	}
	if !strings.Contains(string(cnfRaw), "innodb_buffer_pool_size=64M") {
		t.Fatalf("expected 64M buffer pool for Eco tier:\n%s", string(cnfRaw))
	}
}
