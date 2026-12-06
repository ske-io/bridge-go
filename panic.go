package bridge

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// panicError is a recovered panic, with where it happened.
type panicError struct {
	value any
	// frames are path:line, the panicking call first.
	frames []string
}

func (e *panicError) Error() string { return fmt.Sprintf("panic: %v", e.value) }

// callRecovered runs fn, turning a panic into an error carrying its stack:
// a panic in a job's goroutine would otherwise end the whole process.
func callRecovered(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &panicError{value: v, frames: panicFrames(debug.Stack())}
		}
	}()
	return fn()
}

// panicFrames reads a goroutine's stack, as debug.Stack writes it, into
// path:line entries from the panicking call down: the frames of the
// recovery and of the runtime's panic machinery are left out.
func panicFrames(stack []byte) []string {
	lines := strings.Split(string(stack), "\n")
	start := 0
	for i, line := range lines {
		if strings.HasPrefix(line, "panic(") {
			start = i + 2 // the panic call and its file line
		}
	}
	frames := []string{}
	for i := start; i < len(lines); i++ {
		line := lines[i]
		if !strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if plus := strings.LastIndex(line, " +0x"); plus >= 0 {
			line = line[:plus]
		}
		frames = append(frames, line)
	}
	return frames
}
