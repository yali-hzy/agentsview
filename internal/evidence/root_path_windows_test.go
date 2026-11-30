package evidence

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedirectedRootSpelling(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "PiSessions")
	require.NoError(t, os.Mkdir(root, 0700))
	alias := filepath.Join(parent, "pisessions")
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		t.Skip("directory uses case-sensitive names")
	}
	first, err := resolvedRoot(root, "", os.ErrNotExist)
	require.NoError(t, err)
	second, err := resolvedRoot(alias, "", os.ErrNotExist)
	require.NoError(t, err)
	require.Equal(t, first, second)
}
