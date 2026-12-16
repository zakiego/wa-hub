package wasocket

import (
	"fmt"
	"log"
	"strings"

	waLog "go.mau.fi/whatsmeow/util/log"
)

var levels = map[string]int{"trace": 0, "debug": 0, "info": 1, "warn": 2, "error": 3}

const maxLine = 2000

// logger prints whatsmeow's lines at LOG_LEVEL and above (default warn) as
// "[whatsmeow:<level>] <module> <message>", cut at 2,000 characters.
type logger struct {
	min    int
	module string
}

func newLogger(level, module string) *logger {
	min, ok := levels[strings.ToLower(level)]
	if !ok {
		min = levels["warn"]
	}
	return &logger{min: min, module: module}
}

func (l *logger) print(level string, msg string, args []any) {
	if levels[level] < l.min {
		return
	}
	line := fmt.Sprintf("[whatsmeow:%s] %s %s", level, l.module, fmt.Sprintf(msg, args...))
	if r := []rune(line); len(r) > maxLine {
		line = string(r[:maxLine])
	}
	log.Print(line)
}

func (l *logger) Errorf(msg string, args ...any) { l.print("error", msg, args) }
func (l *logger) Warnf(msg string, args ...any)  { l.print("warn", msg, args) }
func (l *logger) Infof(msg string, args ...any)  { l.print("info", msg, args) }
func (l *logger) Debugf(msg string, args ...any) { l.print("debug", msg, args) }

func (l *logger) Sub(module string) waLog.Logger {
	if l.module != "" {
		module = l.module + "/" + module
	}
	return &logger{min: l.min, module: module}
}
