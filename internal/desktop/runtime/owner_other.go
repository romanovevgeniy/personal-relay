//go:build !linux

package runtime

import "os"

func projectOwner(os.FileInfo) (int, int) { return 1000, 1000 }
