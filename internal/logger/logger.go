package logger

import (
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Logger interface defines the logging contract
type Logger interface {
	Debug(msg string, keysAndValues ...interface{})
	Info(msg string, keysAndValues ...interface{})
	Warn(msg string, keysAndValues ...interface{})
	Error(msg string, keysAndValues ...interface{})
	Fatal(msg string, keysAndValues ...interface{})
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

	return &zapLogger{
		zap: logger.Sugar(),
	}
}

// NewDevelopment creates a development logger with more verbose output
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

	return &zapLogger{
		zap: logger.Sugar(),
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
