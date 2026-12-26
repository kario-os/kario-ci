//go:build !linux

package datacrypt

type fileID struct{}

// Elsewhere a move fails with ErrUnsupported.

func identity(string) (fileID, uint64, error) { return fileID{}, 0, ErrUnsupported }

func copyAttrs(string, string) error { return ErrUnsupported }

func makeNode(string, string) error { return ErrUnsupported }

func freeRoom(string) (int64, error) { return 0, ErrUnsupported }

func trimFS(string) (int64, error) { return 0, ErrUnsupported }
