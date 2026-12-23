package diagnostics

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"gopkg.in/natefinch/lumberjack.v2"
)

func Open(data, name string) (*slog.Logger, io.Closer, error) {
	dir := filepath.Join(data, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	file := &lumberjack.Logger{
		Filename: filepath.Join(dir, name+".jsonl"),
		MaxSize:  5, MaxBackups: 3, MaxAge: 14, Compress: true,
	}
	return slog.New(slog.NewJSONHandler(io.MultiWriter(os.Stdout, file), nil)), file, nil
}
