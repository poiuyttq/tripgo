package kafka

import "testing"

func TestPartitionLagUsesCommittedOffsetAndRetentionBoundary(t *testing.T) {
	tests := []struct {
		name      string
		beginning int64
		end       int64
		committed int64
		want      int64
	}{
		{name: "unread messages", beginning: 0, end: 12, committed: 7, want: 5},
		{name: "uncommitted group starts at beginning", beginning: 0, end: 12, committed: -1, want: 12},
		{name: "committed offset before retained data", beginning: 8, end: 12, committed: 3, want: 4},
		{name: "caught up", beginning: 0, end: 12, committed: 12, want: 0},
		{name: "committed offset past end", beginning: 0, end: 12, committed: 15, want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := partitionLag(test.beginning, test.end, test.committed); got != test.want {
				t.Fatalf("partitionLag() = %d, want %d", got, test.want)
			}
		})
	}
}
