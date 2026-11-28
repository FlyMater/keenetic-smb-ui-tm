package timemachine

import (
	"strconv"
	"strings"
)

// blkid's export format escapes whitespace and shell metacharacters.
func decodeBlockLabel(value string) string {
	var label strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+1 < len(value) {
			i++
			if value[i] == 'x' && i+2 < len(value) {
				if b, err := strconv.ParseUint(value[i+1:i+3], 16, 8); err == nil {
					label.WriteByte(byte(b))
					i += 2
					continue
				}
			}
		}
		label.WriteByte(value[i])
	}
	return strings.ToValidUTF8(label.String(), " ")
}
