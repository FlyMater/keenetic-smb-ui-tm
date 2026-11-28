package timemachine

import "testing"

func TestDecodeBlockLabel(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{`Time\ Machine`, "Time Machine"},
		{`Архив\x20фото`, "Архив фото"},
		{`A\\B`, `A\B`},
	} {
		if got := decodeBlockLabel(tt.input); got != tt.want {
			t.Errorf("label %q = %q, want %q", tt.input, got, tt.want)
		}
	}
}
