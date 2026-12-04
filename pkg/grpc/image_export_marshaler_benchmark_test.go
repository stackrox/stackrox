package grpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// Measure the cost of encoding one result envelope as its scan grows.
func BenchmarkImageExportMarshaler(b *testing.B) {
	variants := exportVariants()
	for _, n := range []int{0, 32, 256} {
		image := exportFixture(n)
		env := map[string]any{"result": image}
		// Give both encoders the same image at each size.
		for name, m := range variants {
			b.Run(fmt.Sprintf("components=%d/encoder=%s", n, name), func(b *testing.B) {
				buf, err := m.Marshal(env)
				require.NoError(b, err)
				b.ReportAllocs()
				for b.Loop() {
					if _, err := m.Marshal(env); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(len(buf)), "encoded-B/image")
			})
		}
	}
}

// Measure the cost of forwarding a complete stream at several record counts.
func BenchmarkExportStream(b *testing.B) {
	// Build each set of records once and reuse it across encoders.
	run := func(size int, name string, build func(int) proto.Message) {
		b.Run(fmt.Sprintf("stream=%d/%s", size, name), func(b *testing.B) {
			records := make([]proto.Message, size)
			for i := range records {
				records[i] = build(i)
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
			mux := runtime.NewServeMux()
			for name, m := range exportVariants() {
				b.Run("encoder="+name, func(b *testing.B) {
					// Validate every flushed record before timing so a truncated stream cannot appear faster.
					preflight := &exportPreflightWriter{ResponseWriter: httptest.NewRecorder()}
					forwardExport(ctx, mux, m, preflight, req, records, io.EOF)
					require.NoError(b, preflight.err)
					require.Equal(b, len(records), preflight.results)
					require.Zero(b, preflight.chunk.Len())
					w := exportWriter{httptest.NewRecorder()}
					b.ReportAllocs()
					sample, err := m.Marshal(map[string]any{"result": records[0]})
					require.NoError(b, err)
					// Time gateway forwarding with response buffering and validation excluded.
					for b.Loop() {
						forwardExport(ctx, mux, m, w, req, records, io.EOF)
					}
					b.ReportMetric(float64(len(sample)+1), "wire-B/record")
				})
			}
		})
	}
	for _, size := range []int{10, 100, 1000} {
		for _, n := range []int{0, 32, 256} {
			// Use the same scan size for standalone images and images nested in workloads.
			scan := exportFixture(n).GetImage().GetScan()
			image := func(i int) *storage.Image { return &storage.Image{Id: fmt.Sprintf("sha256:%064x", i), Scan: scan} }
			run(size, fmt.Sprintf("image/components=%d", n), func(i int) proto.Message { return &v1.ExportImageResponse{Image: image(i)} })
			// Vary the number of images in each workload independently of scan size.
			for _, count := range []int{1, 4} {
				run(size, fmt.Sprintf("workload/images=%d/components=%d", count, n), func(i int) proto.Message {
					response := &v1.VulnMgmtExportWorkloadsResponse{Deployment: &storage.Deployment{Id: fmt.Sprintf("%08d", i)}, LivePods: 2}
					for j := range count {
						response.Images = append(response.Images, image(i*count+j))
					}
					return response
				})
			}
		}
		// Scale repeated fields in deployment and pod records.
		for _, n := range []int{1, 4, 16} {
			run(size, fmt.Sprintf("deployment/containers=%d", n), func(i int) proto.Message {
				d := &storage.Deployment{Id: fmt.Sprintf("%08d", i), Namespace: "production"}
				for j := range n {
					d.Containers = append(d.Containers, &storage.Container{Name: fmt.Sprintf("container-%d", j)})
				}
				return &v1.ExportDeploymentResponse{Deployment: d}
			})
			run(size, fmt.Sprintf("pod/instances=%d", n), func(i int) proto.Message {
				p := &storage.Pod{Id: fmt.Sprintf("%08d", i), Namespace: "production"}
				for j := range n {
					p.LiveInstances = append(p.LiveInstances, &storage.ContainerInstance{ContainerName: fmt.Sprintf("container-%d", j), ContainingPodId: p.GetId()})
				}
				return &v1.ExportPodResponse{Pod: p}
			})
		}
		// Scale the label map in each node record.
		for _, n := range []int{0, 16, 64} {
			run(size, fmt.Sprintf("node/labels=%d", n), func(i int) proto.Message {
				node := &storage.Node{Id: fmt.Sprintf("%08d", i), ClusterName: "production", ContainerRuntimeVersion: "containerd://2.0", Labels: map[string]string{}}
				for j := range n {
					node.Labels[fmt.Sprintf("label-%02d", j)] = "node-label-value"
				}
				return &v1.ExportNodeResponse{Node: node}
			})
		}
	}
}

// Discard timed output so allocations reflect stream encoding.
type exportWriter struct{ http.ResponseWriter }

func (exportWriter) Write(p []byte) (int, error) { return len(p), nil }
func (exportWriter) Flush()                      {}

// ForwardResponseStream writes each compact chunk and its newline before flushing.
type exportPreflightWriter struct {
	http.ResponseWriter
	chunk   bytes.Buffer
	results int
	err     error
}

func (w *exportPreflightWriter) Write(p []byte) (int, error) { return w.chunk.Write(p) }
func (w *exportPreflightWriter) Flush() {
	if w.err != nil {
		return
	}
	var envelope struct{ Result json.RawMessage }
	if err := json.Unmarshal(w.chunk.Bytes(), &envelope); err != nil {
		w.err = err
	} else if len(envelope.Result) == 0 {
		w.err = fmt.Errorf("expected result chunk at record %d", w.results+1)
	} else {
		w.results++
	}
	w.chunk.Reset()
}
