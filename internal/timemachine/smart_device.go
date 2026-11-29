package timemachine

import (
	"crypto/sha256"
	"encoding/hex"
)

// SMARTDevice identifies one physical disk across partition and bind mounts.
type SMARTDevice struct {
	Path string
	id   string
}

// Token identifies this attachment without exposing kernel device metadata.
func (d SMARTDevice) Token() string {
	if d.id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(d.id))
	return hex.EncodeToString(sum[:])
}
