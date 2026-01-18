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
	Debug(msg string, keysAndValues ...interface{})
	Info(msg string, keysAndValues ...interface{})
	Warn(msg string, keysAndValues ...interface{})
	Error(msg string, keysAndValues ...interface{})
	Fatal(msg string, keysAndValues ...interface{})
	Diagnostic(diag Diagnostic)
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

// NewWithLevel creates a new logger instance with specified level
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
func NewDevelopment() Logger {
	config := zap.NewDevelopmentConfig()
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

func (l *zapLogger) Debug(msg string, keysAndValues ...interface{}) {
	l.zap.Debugw(msg, keysAndValues...)
}

func (l *zapLogger) Info(msg string, keysAndValues ...interface{}) {
	l.zap.Infow(msg, keysAndValues...)
}

func (l *zapLogger) Warn(msg string, keysAndValues ...interface{}) {
	l.zap.Warnw(msg, keysAndValues...)
}

func (l *zapLogger) Error(msg string, keysAndValues ...interface{}) {
	l.zap.Errorw(msg, keysAndValues...)
}

func (l *zapLogger) Fatal(msg string, keysAndValues ...interface{}) {
	l.zap.Fatalw(msg, keysAndValues...)
}

// Diagnostic logs a diagnostic message (auto-determines severity)
func (l *zapLogger) Diagnostic(diag Diagnostic) {
	fmt.Println(diag.Render(l.useColor))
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
