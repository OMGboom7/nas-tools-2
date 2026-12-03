package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

// A NAS certificate may name the external domain while the health probe dials
// a loopback address. Authenticate the exact leaf configured on this listener.
func probeTLS(path string) (*tls.Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for {
		block, rest := pem.Decode(raw)
		if block == nil {
			return nil, errors.New("listener certificate missing")
		}
		if block.Type == "CERTIFICATE" {
			return &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, block.Bytes) {
					return errors.New("health endpoint certificate differs from listener certificate")
				}
				return nil
			}}, nil
		}
		raw = rest
	}
}

func healthcheck(ctx context.Context, cfg config.Config) error {
	web, err := cfg.Listener()
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(web.Address)
	if err != nil {
		return err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "localhost"
	}
	target := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/api/v1/health"}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	if web.CertFile != "" {
		target.Scheme = "https"
		transport.TLSClientConfig, err = probeTLS(web.CertFile)
		if err != nil {
			return err
		}
	}
	client := http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("health endpoint HTTP %d", res.StatusCode)
	}
	var result struct{ Status, Service string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result); err != nil {
		return err
	}
	if result.Status != "ok" || result.Service != "nas-tools-go" {
		return errors.New("unexpected health response")
	}
	return nil
}
