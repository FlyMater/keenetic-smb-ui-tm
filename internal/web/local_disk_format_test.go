package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestFormatConfirmationBindsRequestAndIsConsumed(t *testing.T) {
	server := &Server{}
	now := time.Now()
	request := diskFormatRequest{FormatTarget: timemachine.FormatTarget{Disk: "sda", Partition: "sda1", Format: "ntfs"}}
	for _, scenario := range []string{"replay", "changed selection", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			token, err := server.rememberFormatConfirmation(request, timemachine.FormatPlan{}, []string{"all/local-old"}, now, 1)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "replay":
				if confirmation, err := server.takeFormatConfirmation(token, request, now); err != nil ||
					len(confirmation.publications) != 1 || confirmation.publications[0] != "all/local-old" {
					t.Fatalf("first confirmation returned %+v, %v", confirmation, err)
				}
			case "changed selection":
				changed := request
				changed.Partition = ""
				if _, err := server.takeFormatConfirmation(token, changed, now); !errors.Is(err, errFormatConfirmation) {
					t.Fatalf("changing the destructive scope returned %v", err)
				}
			case "expired":
				if _, err := server.takeFormatConfirmation(token, request, now.Add(4*time.Minute)); !errors.Is(err, errFormatConfirmation) {
					t.Fatalf("expired confirmation returned %v", err)
				}
			}
			if _, err := server.takeFormatConfirmation(token, request, now); !errors.Is(err, errFormatConfirmation) {
				t.Fatalf("a consumed confirmation returned %v", err)
			}
		})
	}
}

func TestFormatRouteRequiresAuthJSONAndConfirmation(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	for _, scenario := range []struct {
		name, contentType string
		auth              bool
		status            int
	}{
		{"anonymous", "application/json", false, http.StatusUnauthorized},
		{"non JSON", "text/plain", true, http.StatusBadRequest},
		{"unissued token", "application/json", true, http.StatusConflict},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/local-disks/format",
				strings.NewReader(`{"disk":"sda","format":"ext4","confirmation":"unknown"}`))
			req.Header.Set("Content-Type", scenario.contentType)
			if scenario.auth {
				req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
			}
			res := httptest.NewRecorder()
			server.http.Handler.ServeHTTP(res, req)
			if res.Code != scenario.status {
				t.Fatalf("got %d, want %d: %s", res.Code, scenario.status, res.Body)
			}
		})
	}
}

type stoppedUSBFormatter struct {
	timemachine.USBFormatter
	started bool
}

func (f stoppedUSBFormatter) Format(_ context.Context, _ timemachine.FormatTarget, _ timemachine.FormatProtection,
	_ timemachine.FormatPlan, progress timemachine.FormatProgress) (timemachine.FormatResult, error) {
	progress("checking", false)
	if f.started {
		progress("partitioning", true)
		progress("formatting", true)
		return timemachine.FormatResult{Stage: "formatting"}, errors.New("mkfs failed")
	}
	return timemachine.FormatResult{Stage: "checking"}, errors.New("device is busy")
}

func TestDiskFormatReportsWhetherWritingStarted(t *testing.T) {
	server := &Server{formatter: stoppedUSBFormatter{}}
	request := diskFormatRequest{}
	guard, plan := timemachine.FormatProtection{}, timemachine.FormatPlan{}
	var stages []string
	var writes bool
	progress := func(stage string, writing bool) {
		stages = append(stages, stage)
		writes = writes || writing
	}
	if response, err := server.executeDiskFormat(context.Background(), request, guard, plan, nil, progress); err == nil || response.Status != "" || writes {
		t.Fatalf("preflight failure returned %+v, %v", response, err)
	}
	stages = nil
	server.formatter = stoppedUSBFormatter{started: true}
	response, err := server.executeDiskFormat(context.Background(), request, guard, plan, nil, progress)
	if err != nil || response.Status != "interrupted" || response.Stage != "formatting" || response.Error != "mkfs failed" ||
		!writes || strings.Join(stages, ",") != "checking,partitioning,formatting" {
		t.Fatalf("failure after the first write returned %+v, %v", response, err)
	}
}

func TestDiskFormatStatusRespondsWhileDiskOperationsAreLocked(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	server.operations.Lock()
	defer server.operations.Unlock()
	id := server.startDiskFormatStatus(timemachine.FormatTarget{Disk: "sda"}, 0)

	for _, authenticated := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodGet, "/api/local-disks/format/status", nil)
		if authenticated {
			request.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		}
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			res := httptest.NewRecorder()
			server.http.Handler.ServeHTTP(res, request)
			done <- res
		}()
		select {
		case res := <-done:
			if !authenticated {
				if res.Code != http.StatusUnauthorized {
					t.Fatalf("unauthenticated status returned %d", res.Code)
				}
				continue
			}
			var status diskFormatStatus
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil ||
				status.ID != id || status.Status != "running" || status.Stage != "checking" || status.Disk != "sda" {
				t.Fatalf("unexpected status response %d: %s", res.Code, res.Body)
			}
		case <-time.After(time.Second):
			t.Fatal("format status was blocked by the operations lock")
		}
	}
}

func TestResumeDiskFormatRejectsAnonymousAndStaleRequests(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	server.formatStatus = diskFormatStatus{
		ID: 8, result: timemachine.FormatResult{UUID: "abcd-1234"},
		diskFormatResponse: diskFormatResponse{Status: "formatted", UUID: "abcd-1234"},
	}
	for _, scenario := range []struct {
		body string
		auth bool
		code int
	}{
		{`{"id":8}`, false, http.StatusUnauthorized},
		{`{"id":7}`, true, http.StatusConflict},
		{`{"id":8,"confirmation":"erase"}`, true, http.StatusBadRequest},
		{`{"id":8}`, true, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/local-disks/format/resume", strings.NewReader(scenario.body))
		req.Header.Set("Content-Type", "application/json")
		if scenario.auth {
			req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		}
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		if res.Code != scenario.code {
			t.Fatalf("got %d, want %d: %s", res.Code, scenario.code, res.Body)
		}
	}
	if server.formatStatus.Status != "formatted" || server.formatStatus.Stage != "mounting" || server.formatStatus.Error == "" {
		t.Fatalf("missing device is not shown as a recoverable mount failure: %+v", server.formatStatus)
	}
}

func TestWaitForFormattedMount(t *testing.T) {
	for _, test := range []struct {
		name         string
		nativeWorks  bool
		checkErr     error
		wantFallback bool
	}{
		{"Keenetic recognizes the volume", true, nil, false},
		{"Keenetic reports an unknown HFS volume", false, nil, true},
		{"mount exists but is read-only", false, errors.New("USB volume is mounted read-only"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			native, done := context.WithCancel(ctx)
			defer done()
			var mounted, fallbackCalled bool
			check := func(context.Context) (bool, error) { return mounted, test.checkErr }
			tryNative := func(context.Context) {
				mounted = test.nativeWorks
				done()
			}
			fallback := func(context.Context) error {
				fallbackCalled, mounted = true, true
				return nil
			}
			err := waitForFormattedMount(ctx, native, check, func() {}, tryNative, fallback)
			if !errors.Is(err, test.checkErr) || fallbackCalled != test.wantFallback {
				t.Fatalf("got %v, fallback=%v; want %v, fallback=%v", err, fallbackCalled, test.checkErr, test.wantFallback)
			}
		})
	}
}
