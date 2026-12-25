package uploadrequest

import (
	"fmt"
	"strings"

	"github.com/jdelic/artifactsd/internal/paths"
)

// CleanTargetFolder normalizes the folder uploads through a link are stored
// in. Empty (or just slashes) means the collection root. Files stored under a
// folder that is not normalized cannot be opened at any URL (artifactsd-o1c).
func CleanTargetFolder(folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if strings.Trim(folder, "/") == "" {
		return "", nil
	}
	clean, err := paths.Clean(folder)
	if err != nil {
		return "", fmt.Errorf("invalid target folder %q: %w", folder, err)
	}
	return clean, nil
}
