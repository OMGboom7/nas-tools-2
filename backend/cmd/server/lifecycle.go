package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/httpserver"
	"github.com/0xforee/nas-tools/backend/internal/maintenance"
	"github.com/0xforee/nas-tools/backend/internal/runlog"
)

type lifecycle struct {
	mu      sync.Mutex
	restart chan struct{}
	update  func(context.Context) (bool, error)
}

func (l *lifecycle) request(ctx context.Context, update bool) error {
	if !l.mu.TryLock() {
		return errors.New("系统维护正在进行")
	}
	defer l.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return errors.New("服务正在关闭")
	}
	select {
	case <-l.restart:
		return nil
	default:
	}
	if update {
		ready, err := l.update(ctx)
		if err != nil || !ready {
			return err
		}
	}
	close(l.restart)
	return nil
}

// Retain an installation symlink when it points at this binary, so an
// updater can replace the release behind that link before the next exec.
func executablePath() (string, error) {
	current, err := os.Executable()
	if err != nil {
		return "", err
	}
	if named, err := exec.LookPath(os.Args[0]); err == nil {
		a, ae := os.Stat(current)
		b, be := os.Stat(named)
		if ae == nil && be == nil && os.SameFile(a, b) {
			return filepath.Abs(named)
		}
	}
	return current, nil
}

func serveApplication(ctx context.Context, cfg config.Config, control *lifecycle) error {
	release, err := holdApplication(cfg)
	if err != nil {
		return err
	}
	defer release()
	web, err := cfg.Listener()
	if err != nil {
		return err
	}
	server := &http.Server{Addr: web.Address, ReadHeaderTimeout: 5 * time.Second}
	if web.CertFile != "" {
		pair, err := tls.LoadX509KeyPair(web.CertFile, web.KeyFile)
		if err != nil {
			return err
		}
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}}
	}
	listener, err := net.Listen("tcp", web.Address)
	if err != nil {
		return err
	}
	defer listener.Close()
	workers, cancel := context.WithCancel(ctx)
	defer cancel()
	handler, wait, err := httpserver.NewWithMaintenance(workers, cfg, func(update bool) error { return control.request(ctx, update) })
	if err != nil {
		return err
	}
	defer func() { cancel(); wait() }()
	server.Handler = handler
	shutdown := make(chan error, 1)
	go func() {
		select {
		case <-workers.Done():
		case <-control.restart:
		}
		cancel()
		if cfg.RunLog != nil {
			cfg.RunLog.Close()
		}
		drain, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		shutdown <- server.Shutdown(drain)
	}()
	slog.Info("Go server started", "version", releaseVersion, "address", listener.Addr(), "https", web.CertFile != "", "native", cfg.DisableLegacy)
	closeDesktop := startDesktop(cfg.ApplicationConfigPath, listener.Addr().String(), web.CertFile != "", cancel)
	defer closeDesktop()
	var serveErr error
	if web.CertFile != "" {
		serveErr = server.ServeTLS(listener, "", "")
	} else {
		serveErr = server.Serve(listener)
	}
	cancel()
	if err := <-shutdown; err != nil {
		_ = server.Close()
		// An uncooperative handler must not outlive the data-directory lock.
		wait()
		slog.Error("server shutdown failed", "error", err)
		os.Exit(1)
	}
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func runApplication(ctx context.Context, journal *runlog.Buffer) error {
	path, err := executablePath()
	if err != nil {
		return err
	}
	control := &lifecycle{restart: make(chan struct{}), update: func(ctx context.Context) (bool, error) { return maintenance.Update(ctx, config.ApplicationPath()) }}
	err = withInstallationAssets(func() error {
		cfg, err := config.FromEnv()
		if err != nil {
			return err
		}
		cfg.RunLog = journal
		return serveApplication(ctx, cfg, control)
	})
	if err != nil {
		return err
	}
	// At this point the HTTP response has drained, workers have stopped,
	// and the original process has released its application lock.
	if ctx.Err() == nil {
		select {
		case <-control.restart:
			return restartProcess(path)
		default:
		}
	}
	return nil
}
