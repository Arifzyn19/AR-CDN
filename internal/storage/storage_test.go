package storage

import (
	"fmt"
	"testing"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

func TestSelect(t *testing.T) {
	parts := []domain.Part{{Index: 0, Size: 10}, {Index: 1, Size: 10}, {Index: 2, Size: 5}}
	tests := []struct {
		offset, length int64
		want           string // index:offset+length
	}{
		{0, 25, "0:0+10 1:0+10 2:0+5 "},
		{0, 10, "0:0+10 "},
		{10, 1, "1:0+1 "},
		{9, 2, "0:9+1 1:0+1 "},
		{24, 1, "2:4+1 "},
		{5, 17, "0:5+5 1:0+10 2:0+2 "},
		{0, 0, "error"},
		{0, 26, "error"},
		{25, 1, "error"},
		{-1, 1, "error"},
		{1, 1<<63 - 1, "error"},
	}
	for _, tt := range tests {
		got := ""
		slices, err := Select(parts, tt.offset, tt.length)
		for _, s := range slices {
			got += fmt.Sprintf("%d:%d+%d ", s.Part.Index, s.Offset, s.Length)
		}
		if err != nil {
			got = "error"
		}
		if got != tt.want {
			t.Errorf("Select(%d, %d) = %q, harusnya %q", tt.offset, tt.length, got, tt.want)
		}
	}
	if _, err := Select([]domain.Part{parts[0], parts[2]}, 0, 5); err == nil {
		t.Error("part yang hilang tidak terdeteksi")
	}
}
