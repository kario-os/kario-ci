package datacrypt

// SetMoveCut has f called before each step of a move (nil: none).
func SetMoveCut(f func(step string) error) { moveCut = f }
