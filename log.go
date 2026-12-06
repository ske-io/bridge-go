package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Logs in the structured format the platform's logs page reads. On the
// platform every record is one JSON line on stderr:
//
//	{"message":"...","level_name":"ERROR","context":{...},"channel":"app",
//	 "datetime":"2026-10-28T09:30:00.123+00:00","extra":{}}
//
// context carries the record's attributes (groups as nested objects), the
// request's id as request_id when the record was logged with a request's
// context, and, for a record with an error attribute, exception.

// ChannelKey is the attribute naming a record's channel ("app" when unset):
// slog.New(h).With(bridge.ChannelKey, "billing").
const ChannelKey = "channel"

// ExceptionKey is where a record's error goes in its context.
const ExceptionKey = "exception"

// The platform's levels beyond slog's four. slog's Debug, Info, Warn and
// Error are DEBUG, INFO, WARNING and ERROR; a level between two named ones
// takes the lower name.
const (
	LevelNotice    slog.Level = 2
	LevelCritical  slog.Level = 12
	LevelAlert     slog.Level = 16
	LevelEmergency slog.Level = 20
)

// maxCauses is the deepest chain of wrapped errors written for one record.
const maxCauses = 8

// LevelName is the platform's name for a slog level.
func LevelName(level slog.Level) string {
	switch {
	case level < slog.LevelInfo:
		return "DEBUG"
	case level < LevelNotice:
		return "INFO"
	case level < slog.LevelWarn:
		return "NOTICE"
	case level < slog.LevelError:
		return "WARNING"
	case level < LevelCritical:
		return "ERROR"
	case level < LevelAlert:
		return "CRITICAL"
	case level < LevelEmergency:
		return "ALERT"
	default:
		return "EMERGENCY"
	}
}

// LogHandler is the handler an application's logger should use: on the
// platform, the JSON handler writing to stderr; off it, or with
// SKE_LOG_FORMAT=plain, slog's text handler on stderr. opts may be nil.
//
//	slog.SetDefault(slog.New(bridge.LogHandler(nil)))
func LogHandler(opts *slog.HandlerOptions) slog.Handler {
	if OnPlatform() && !strings.EqualFold(os.Getenv("SKE_LOG_FORMAT"), "plain") {
		return NewLogHandler(os.Stderr, opts)
	}
	return slog.NewTextHandler(os.Stderr, opts)
}

// NewLogHandler returns a handler writing each record to w as one JSON line
// in the platform's format, whether on the platform or not. opts may be nil;
// its Level is honoured, and ReplaceAttr is called as slog's own handlers
// call it: for every attribute, and for the built-in time, level and
// message under slog.TimeKey, slog.LevelKey and slog.MessageKey (groups
// nil). A replaced built-in is written in its envelope field; a removed time
// leaves datetime out, while a removed message is written empty and a
// removed level keeps the record's, as the envelope needs both. AddSource
// is not used: the source is written as an exception's file.
//
// The first attribute whose value is an error becomes context.exception:
// its class (the error's type), message, file (where it was logged, as
// path:line), trace and previous, the error it wraps. A Go error carries no
// stack, so trace is empty, except for a panic the bridge recovered: then
// file is where it panicked and trace the calls that led there.
func NewLogHandler(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
	h := &logHandler{w: w, mu: &sync.Mutex{}}
	if opts != nil {
		h.opts = *opts
	}
	return h
}

type logHandler struct {
	w    io.Writer
	mu   *sync.Mutex
	opts slog.HandlerOptions

	channel string
	attrs   []scopedAttr
	groups  []string
}

// scopedAttr is an attribute added with WithAttrs, under the groups open then.
type scopedAttr struct {
	groups []string
	attr   slog.Attr
}

func (h *logHandler) Enabled(_ context.Context, level slog.Level) bool {
	threshold := slog.LevelInfo
	if h.opts.Level != nil {
		threshold = h.opts.Level.Level()
	}
	return level >= threshold
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.attrs = append([]scopedAttr(nil), h.attrs...)
	for _, a := range attrs {
		if len(h.groups) == 0 && a.Key == ChannelKey {
			c.channel = a.Value.Resolve().String()
			continue
		}
		c.attrs = append(c.attrs, scopedAttr{groups: h.groups, attr: a})
	}
	return &c
}

func (h *logHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.groups = append(append([]string(nil), h.groups...), name)
	return &c
}

func (h *logHandler) Handle(ctx context.Context, r slog.Record) error {
	b := recordBuilder{h: h, context: map[string]any{}, channel: h.channel, pc: r.PC}
	for _, s := range h.attrs {
		b.add(s.groups, s.attr)
	}
	r.Attrs(func(a slog.Attr) bool {
		b.add(h.groups, a)
		return true
	})
	if id := RequestIDFrom(ctx); id != "" {
		if _, set := b.context["request_id"]; !set {
			b.context["request_id"] = id
		}
	}
	if b.err != nil {
		b.context[ExceptionKey] = exceptionRecord(b.err, b.file(), 0)
	}
	channel := b.channel
	if channel == "" {
		channel = "app"
	}

	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	message, levelName, datetime := r.Message, LevelName(r.Level), formatDatetime(t)
	if replace := h.opts.ReplaceAttr; replace != nil {
		if a := replace(nil, slog.Time(slog.TimeKey, t)); a.Key == "" {
			datetime = ""
		} else if v := a.Value.Resolve(); v.Kind() == slog.KindTime {
			datetime = formatDatetime(v.Time())
		} else {
			datetime = v.String()
		}
		if a := replace(nil, slog.Any(slog.LevelKey, r.Level)); a.Key != "" {
			if level, ok := a.Value.Resolve().Any().(slog.Level); ok {
				levelName = LevelName(level)
			} else {
				levelName = a.Value.Resolve().String()
			}
		}
		if a := replace(nil, slog.String(slog.MessageKey, r.Message)); a.Key != "" {
			message = a.Value.Resolve().String()
		} else {
			message = ""
		}
	}
	line, err := marshal(envelope{
		Message:   message,
		LevelName: levelName,
		Context:   b.context,
		Channel:   channel,
		Datetime:  datetime,
		Extra:     map[string]any{},
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err = h.w.Write(line)
	return err
}

type envelope struct {
	Message   string         `json:"message"`
	LevelName string         `json:"level_name"`
	Context   map[string]any `json:"context"`
	Channel   string         `json:"channel"`
	Datetime  string         `json:"datetime,omitempty"`
	Extra     map[string]any `json:"extra"`
}

// formatDatetime is t in UTC, to the millisecond, with its offset written
// out.
func formatDatetime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000") + "+00:00"
}

// marshal encodes v as one line, leaving <, > and & as they are.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type recordBuilder struct {
	h       *logHandler
	context map[string]any
	channel string
	err     error
	pc      uintptr
}

func (b *recordBuilder) add(groups []string, a slog.Attr) {
	if b.h.opts.ReplaceAttr != nil && a.Value.Kind() != slog.KindGroup {
		a = b.h.opts.ReplaceAttr(groups, a)
	}
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if len(groups) == 0 && a.Key == ChannelKey {
		b.channel = a.Value.String()
		return
	}
	if err, ok := a.Value.Any().(error); ok && a.Value.Kind() == slog.KindAny {
		if b.err == nil {
			b.err = err
			return
		}
	}
	target := b.context
	for _, g := range groups {
		next, ok := target[g].(map[string]any)
		if !ok {
			next = map[string]any{}
			target[g] = next
		}
		target = next
	}
	if a.Value.Kind() == slog.KindGroup {
		inner := a.Value.Group()
		if len(inner) == 0 {
			return
		}
		path := groups
		if a.Key != "" {
			path = append(append([]string(nil), groups...), a.Key)
		}
		for _, ia := range inner {
			b.add(path, ia)
		}
		return
	}
	target[a.Key] = jsonValue(a.Value)
}

// file is where the record was logged, as path:line.
func (b *recordBuilder) file() string {
	if b.pc == 0 {
		return ""
	}
	frame, _ := runtime.CallersFrames([]uintptr{b.pc}).Next()
	if frame.File == "" {
		return ""
	}
	return frame.File + ":" + strconv.Itoa(frame.Line)
}

// jsonValue is an attribute's value as JSON can carry it.
func jsonValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindTime:
		return v.Time().Format(time.RFC3339Nano)
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindAny:
		a := v.Any()
		if err, ok := a.(error); ok {
			return err.Error()
		}
		if _, err := json.Marshal(a); err != nil {
			return fmt.Sprintf("%+v", a)
		}
		return a
	default:
		return v.Any()
	}
}

type exception struct {
	Class    string     `json:"class"`
	Message  string     `json:"message"`
	File     *string    `json:"file"`
	Trace    []string   `json:"trace"`
	Previous *exception `json:"previous,omitempty"`
}

func exceptionRecord(err error, file string, depth int) *exception {
	e := &exception{Class: fmt.Sprintf("%T", err), Message: err.Error(), Trace: []string{}}
	if p, ok := err.(*panicError); ok && len(p.frames) > 0 {
		file, e.Trace = p.frames[0], p.frames[1:]
	}
	if file != "" {
		e.File = &file
	}
	if depth < maxCauses {
		if cause := unwrapOne(err); cause != nil {
			e.Previous = exceptionRecord(cause, "", depth+1)
		}
	}
	return e
}

// unwrapOne is the error err wraps: the first, for one that wraps several.
func unwrapOne(err error) error {
	if cause := errors.Unwrap(err); cause != nil {
		return cause
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range multi.Unwrap() {
			if cause != nil {
				return cause
			}
		}
	}
	return nil
}
