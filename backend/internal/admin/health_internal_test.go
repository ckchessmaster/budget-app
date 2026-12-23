package admin

import (
	"testing"
)

func TestFinalizePostgresTableStat(t *testing.T) {
	tests := []struct {
		name              string
		in                PostgresTableStat
		wantDeadRatio     float64
		wantSeqRatio      float64
		wantWarning       string
		wantStatsStaleRet bool // StatsStale is preserved as-is
	}{
		{
			name: "stats-reset recovery with catalog fallback row count",
			// Analyzed at 5,000 rows, stats reset, dead counter picked up 5 stale
			// tuples. Before the pg_class.reltuples fallback this computed
			// dead/(0+5) = 1.0 and suppressed the seq-scan warning; with the
			// fallback row count it is 5/5005 ~ 0.001 and the warning fires.
			in:                PostgresTableStat{LiveTuples: 5000, DeadTuples: 5, SeqScan: 2534, IdxScan: 0, StatsStale: true},
			wantDeadRatio:     0.001,
			wantSeqRatio:      1.0,
			wantWarning:       "high_seq_scan",
			wantStatsStaleRet: true,
		},
		{
			name:          "high_dead_tuples on large table",
			in:            PostgresTableStat{LiveTuples: 2000, DeadTuples: 600, SeqScan: 10, IdxScan: 100},
			wantDeadRatio: 0.2308,
			wantSeqRatio:  0.0909,
			wantWarning:   "high_dead_tuples",
		},
		{
			name:          "no false warning below 1000 effective rows",
			in:            PostgresTableStat{LiveTuples: 999, DeadTuples: 900, SeqScan: 500, IdxScan: 0},
			wantDeadRatio: 0.4739,
			wantSeqRatio:  1.0,
			wantWarning:   "",
		},
		{
			name:          "healthy large table stays OK",
			in:            PostgresTableStat{LiveTuples: 5000, DeadTuples: 50, SeqScan: 3, IdxScan: 4000},
			wantDeadRatio: 0.0099,
			wantSeqRatio:  0.0007,
			wantWarning:   "",
		},
		{
			name:          "seq scan warning requires seq above idx",
			in:            PostgresTableStat{LiveTuples: 5000, DeadTuples: 0, SeqScan: 100, IdxScan: 200},
			wantDeadRatio: 0,
			wantSeqRatio:  0.3333,
			wantWarning:   "",
		},
		{
			name:          "empty table has zero ratios",
			in:            PostgresTableStat{},
			wantDeadRatio: 0,
			wantSeqRatio:  0,
			wantWarning:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := finalizePostgresTableStat(tt.in)
			if got.DeadTupleRatio != tt.wantDeadRatio {
				t.Errorf("DeadTupleRatio = %v, want %v", got.DeadTupleRatio, tt.wantDeadRatio)
			}
			if got.SeqScanRatio != tt.wantSeqRatio {
				t.Errorf("SeqScanRatio = %v, want %v", got.SeqScanRatio, tt.wantSeqRatio)
			}
			if got.Warning != tt.wantWarning {
				t.Errorf("Warning = %q, want %q", got.Warning, tt.wantWarning)
			}
			if got.StatsStale != tt.in.StatsStale || tt.wantStatsStaleRet && !got.StatsStale {
				t.Errorf("StatsStale = %v, want %v", got.StatsStale, tt.in.StatsStale)
			}
			if got.LiveTuples != tt.in.LiveTuples || got.DeadTuples != tt.in.DeadTuples {
				t.Errorf("finalize mutated counts: %+v", got)
			}
		})
	}
}
