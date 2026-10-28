package logger

import (
	"fmt"
	"os"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Diagnostic interface for rich error messages
type Diagnostic interface {
	Render(useColor bool) string
	RenderSimple() string
	Error() string
}

// Logger interface defines the logging contract
type Logger interface {
	Debug(msg string, keysAndValues ...any)
	Info(msg string, keysAndValues ...any)
	Warn(msg string, keysAndValues ...any)
	Error(msg string, keysAndValues ...any)
	Fatal(msg string, keysAndValues ...any)
	ErrorDiagnostic(diag Diagnostic)
	PrintDiagnostic(diag Diagnostic)
}

// zapLogger implements Logger interface using zap
type zapLogger struct {
	zap      *zap.SugaredLogger
	useColor bool
}

// New creates a new logger instance
func New() Logger {
	return NewWithLevel("info")
}

// NewWithLevel creates a new logger instance with the specified level.
//
// An unrecognized level string is clamped to "info", so no level input can
// make the build fail.
//
// Build below panics only if the hard-coded production config handed to zap
// is invalid — a programmer error, in the spirit of zap's own Must-style
// helpers — and is unreachable from any runtime input. There is deliberately
// no silent fallback logger.
func NewWithLevel(level string) Logger {
	config := zap.NewProductionConfig()

	var zapLevel zapcore.Level
	switch level {
	case "debug":
		zapLevel = zapcore.DebugLevel
	case "info":
		zapLevel = zapcore.InfoLevel
	case "warn":
		zapLevel = zapcore.WarnLevel
	case "error":
		zapLevel = zapcore.ErrorLevel
	default:
		// Unknown level: clamp to info rather than fail
		zapLevel = zapcore.InfoLevel
	}

	config.Level = zap.NewAtomicLevelAt(zapLevel)
	config.Encoding = "console"
	config.EncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	config.EncoderConfig.ConsoleSeparator = " "

	// Simplify output format for better readability
	config.EncoderConfig.TimeKey = ""       // Remove timestamp for cleaner output
	config.EncoderConfig.CallerKey = ""     // Remove caller info
	config.EncoderConfig.StacktraceKey = "" // Remove stacktrace
	config.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	config.EncoderConfig.EncodeDuration = zapcore.StringDurationEncoder

	logger, err := config.Build()
	if err != nil {
		panic(err)
	}

	// Check if we should use colors (typically yes for TTY)
	useColor := true
	if os.Getenv("NO_COLOR") != "" {
		useColor = false
	}

	return &zapLogger{
		zap:      logger.Sugar(),
		useColor: useColor,
	}
}

func (l *zapLogger) Debug(msg string, keysAndValues ...any) {
	l.zap.Debugw(msg, keysAndValues...)
}

func (l *zapLogger) Info(msg string, keysAndValues ...any) {
	l.zap.Infow(msg, keysAndValues...)
}

func (l *zapLogger) Warn(msg string, keysAndValues ...any) {
	l.zap.Warnw(msg, keysAndValues...)
}

func (l *zapLogger) Error(msg string, keysAndValues ...any) {
	l.zap.Errorw(msg, keysAndValues...)
}

func (l *zapLogger) Fatal(msg string, keysAndValues ...any) {
	l.zap.Fatalw(msg, keysAndValues...)
}

// ErrorDiagnostic logs a diagnostic as an error and adds to zap logs
func (l *zapLogger) ErrorDiagnostic(diag Diagnostic) {
	// Print the formatted diagnostic
	fmt.Println(diag.Render(l.useColor))
	// Also log to zap for structured logging
	l.zap.Errorw("diagnostic error", "code", diag.Error())
}

// PrintDiagnostic prints a diagnostic without adding to zap logs
func (l *zapLogger) PrintDiagnostic(diag Diagnostic) {
	fmt.Println(diag.Render(l.useColor))
}
