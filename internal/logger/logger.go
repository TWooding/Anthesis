package logger

import (
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Logger interface defines the logging contract
type Logger interface {
	Debug(args ...interface{})
	Info(args ...interface{})
	Warn(args ...interface{})
	Error(args ...interface{})
	Fatal(args ...interface{})
	WithField(key string, value interface{}) Logger
	WithError(err error) Logger
}

// zapLogger implements Logger interface using zap
type zapLogger struct {
	zap *zap.SugaredLogger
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

	// Simplify output format for better readability
	config.EncoderConfig.TimeKey = ""       // Remove timestamp for cleaner output
	config.EncoderConfig.CallerKey = ""     // Remove caller info
	config.EncoderConfig.StacktraceKey = "" // Remove stacktrace
	config.EncoderConfig.MessageKey = "message"
	config.EncoderConfig.LevelKey = "level"

	logger, err := config.Build()
	if err != nil {
		panic(err)
	}

	return &zapLogger{
		zap: logger.Sugar(),
	}
}

// NewDevelopment creates a development logger with more verbose output
func NewDevelopment() Logger {
	config := zap.NewDevelopmentConfig()
	config.EncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder

	// Simplify output format for better readability
	config.EncoderConfig.TimeKey = ""       // Remove timestamp for cleaner output
	config.EncoderConfig.CallerKey = ""     // Remove caller info
	config.EncoderConfig.StacktraceKey = "" // Remove stacktrace
	config.EncoderConfig.MessageKey = "message"
	config.EncoderConfig.LevelKey = "level"

	logger, err := config.Build()
	if err != nil {
		panic(err)
	}

	return &zapLogger{
		zap: logger.Sugar(),
	}
}

func (l *zapLogger) Debug(args ...interface{}) {
	l.zap.Debug(args...)
}

func (l *zapLogger) Info(args ...interface{}) {
	l.zap.Info(args...)
}

func (l *zapLogger) Warn(args ...interface{}) {
	l.zap.Warn(args...)
}

func (l *zapLogger) Error(args ...interface{}) {
	l.zap.Error(args...)
}

func (l *zapLogger) Fatal(args ...interface{}) {
	l.zap.Fatal(args...)
}

func (l *zapLogger) WithField(key string, value interface{}) Logger {
	return &zapLogger{
		zap: l.zap.With(key, value),
	}
}

func (l *zapLogger) WithError(err error) Logger {
	return &zapLogger{
		zap: l.zap.With("error", err),
	}
}
