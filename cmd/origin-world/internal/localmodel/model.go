// Package localmodel connects only to explicitly selected loopback model servers.
package localmodel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	loopback   = "127.0.0.1"
	probeLimit = 64 << 10
	probeTime  = 2 * time.Second
)

var (
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	errPort   = errors.New("Local model port must be in 1024–65535")

	// ErrStopUnconfirmed means the caller must keep the process cache intact.
	ErrStopUnconfirmed = errors.New("Could not confirm that the owned model process has stopped")
)

func validPort(port int) bool {
	return port >= 1024 && port <= 65535
}

// Probe returns the safe model IDs advertised by the given IPv4 loopback port.
// It never retries a request at another endpoint or forwards credentials.
func Probe(ctx context.Context, port int) ([]string, error) {
	return probe(ctx, port, loopbackDial)
}

type dialContext func(context.Context, string, string) (net.Conn, error)

func loopbackDial(ctx context.Context, _ string, address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: probeTime}
	return dialer.DialContext(ctx, "tcp4", address)
}

func probe(ctx context.Context, port int, dial dialContext) ([]string, error) {
	body, err := getLocalJSON(ctx, port, "/v1/models", dial)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil {
		return nil, errors.New("Local model service returned no valid model list")
	}
	names := make([]string, 0, len(response.Data))
	seen := make(map[string]bool)
	for _, model := range response.Data {
		if modelName.MatchString(model.ID) && !seen[model.ID] {
			seen[model.ID] = true
			names = append(names, model.ID)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("Local model service has no selectable model")
	}
	return names, nil
}

func getLocalJSON(ctx context.Context, port int, path string, dial dialContext) ([]byte, error) {
	if !validPort(port) {
		return nil, errPort
	}
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	address := net.JoinHostPort(loopback, strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+path, nil)
	if err != nil {
		return nil, errors.New("Could not create a local model probe request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "")
	client := http.Client{
		Transport: &http.Transport{
			DialContext:            dial,
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 16 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Could not connect to the local model service")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("Local model service is not ready or does not support this request")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, probeLimit+1))
	if err != nil || len(body) > probeLimit {
		return nil, errors.New("Failed to read the local model service response, or the response was too large")
	}
	return body, nil
}

// Service represents a single process owned by this application.
// Closing it does not affect servers the user connected to separately.
type Service struct {
	port     int
	pid      int
	model    string
	shutdown func() error
	once     sync.Once
	closeErr error
}

// Port is the selected IPv4 loopback port.
func (s *Service) Port() int { return s.port }

// Model is the fixed alias of the user-selected weights.
func (s *Service) Model() string { return s.model }

// PID is the process ID of the owned server.
func (s *Service) PID() int { return s.pid }

// Close stops the owned server. It is safe to call more than once.
func (s *Service) Close() error {
	s.once.Do(func() {
		if s.shutdown != nil {
			s.closeErr = s.shutdown()
		}
	})
	return s.closeErr
}
