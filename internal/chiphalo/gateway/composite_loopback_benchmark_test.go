package gateway

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
)

// BenchmarkCompositeLoopback replays local Responses fixtures through real
// HTTP listeners. The upstream mock emits a short deterministic SSE response.
// Claude also crosses the native Responses-to-Messages hop.
func BenchmarkCompositeLoopback(b *testing.B) {
	root := os.Getenv("CPA_BENCH_FIXTURES")
	if root == "" {
		b.Skip("set CPA_BENCH_FIXTURES to the directory containing context-{16,32,48}m.private.json")
	}
	transport := &http.Transport{}
	b.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	for _, model := range []string{"gpt-6.1-sol", "claude-opus-5-5", "deepseek-v4.1-flash"} {
		for _, mib := range []int{16, 32, 48} {
			b.Run(fmt.Sprintf("%s/%dMiB", model, mib), func(b *testing.B) {
				raw, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("context-%dm.private.json", mib)))
				if err != nil {
					b.Fatal(err)
				}
				doc := ojson.NewDoc(raw)
				if err := doc.Set("model", model); err != nil {
					b.Fatal(err)
				}
				payload := doc.Bytes()
				captureDir := os.Getenv("CPA_BENCH_CAPTURE")
				var capture []byte
				arrived := make(chan time.Time, 1)
				mock := newConversionBenchmarkHarness(b, func(r *http.Request) {
					if captureDir != "" {
						var readErr error
						capture, readErr = io.ReadAll(r.Body)
						if readErr != nil {
							b.Error(readErr)
						}
					} else if _, err := io.Copy(io.Discard, r.Body); err != nil {
						b.Error(err)
					}
					arrived <- time.Now()
				})
				gateway := httptest.NewServer(mock.router)
				b.Cleanup(gateway.Close)
				request := func() (time.Duration, time.Duration) {
					req, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/responses", bytes.NewReader(payload))
					if err != nil {
						b.Fatal(err)
					}
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("User-Agent", "codex_cli_rs/local-only-benchmark")
					start := time.Now()
					resp, err := client.Do(req)
					if err != nil {
						b.Fatal(err)
					}
					defer resp.Body.Close()
					if resp.StatusCode != 200 {
						b.Fatalf("gateway status %d", resp.StatusCode)
					}
					s := bufio.NewScanner(resp.Body)
					var ttft time.Duration
					completed := false
					for s.Scan() {
						line := s.Bytes()
						if ttft == 0 && bytes.Contains(line, []byte("response.output_text.delta")) {
							ttft = time.Since(start)
						}
						completed = completed || bytes.Contains(line, []byte("response.completed"))
					}
					if err := s.Err(); err != nil {
						b.Fatal(err)
					}
					if ttft == 0 || !completed {
						b.Fatal("mock protocol did not emit first text and terminal event")
					}
					select {
					case when := <-arrived:
						return when.Sub(start), ttft
					default:
						b.Fatal("the upstream mock did not receive the request")
						return 0, 0
					}
				}
				request()
				b.ReportAllocs()
				b.SetBytes(int64(len(payload)))
				var inbound, first time.Duration
				b.ResetTimer()
				cpu := pipelineCPUSeconds()
				for i := 0; i < b.N; i++ {
					toMock, ttft := request()
					inbound += toMock
					first += ttft
				}
				b.StopTimer()
				b.ReportMetric(float64(inbound.Nanoseconds())/float64(b.N), "mock-ns/op")
				b.ReportMetric(float64(first.Nanoseconds())/float64(b.N), "ttft-ns/op")
				b.ReportMetric((pipelineCPUSeconds()-cpu)*1e9/float64(b.N), "cpu-ns/op")
				if captureDir != "" {
					name := fmt.Sprintf("%s-%d-wire.private.json", model, mib)
					if err := os.WriteFile(filepath.Join(captureDir, name), capture, 0600); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
