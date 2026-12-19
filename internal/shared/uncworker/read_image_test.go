package uncworker

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

type imageStubHandler struct {
	stubHandler
	result ImageReadResult
	err    error
}

func (h *imageStubHandler) ReadImage(context.Context, string) (ImageReadResult, error) {
	return h.result, h.err
}

func TestReadImageChunks(t *testing.T) {
	root := mustParseTestRoot(t, `\\wsl.localhost\Ubuntu\home\dev\proj`)
	start := func(t *testing.T, handler Handler) *Client {
		t.Helper()
		clock := newFakeClock(time.Now())
		client, err := StartClient(context.Background(), root, ClientOptions{
			Runner: newFakeRunner(clock, fakeProcessConfig{handler: handler}),
			Clock:  clock,
		})
		if err != nil {
			t.Fatalf("StartClient: %v", err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}

	t.Run("image larger than one frame arrives whole", func(t *testing.T) {
		data := bytes.Repeat([]byte{0xAB, 0x01, 0x7F}, MaxImageBytes/3)
		client := start(t, &imageStubHandler{result: ImageReadResult{Data: data, Size: int64(len(data)), MtimeNS: 7}})
		res, err := client.ReadImage(context.Background(), "docs/a.png")
		if err != nil {
			t.Fatalf("ReadImage: %v", err)
		}
		if !bytes.Equal(res.Data, data) || res.Truncated || res.Size != int64(len(data)) || res.MtimeNS != 7 {
			t.Fatalf("got %d bytes truncated=%v size=%d", len(res.Data), res.Truncated, res.Size)
		}
	})

	t.Run("truncated flag is passed through", func(t *testing.T) {
		data := make([]byte, MaxImageBytes)
		client := start(t, &imageStubHandler{result: ImageReadResult{Data: data, Size: MaxImageBytes + 1, Truncated: true}})
		res, err := client.ReadImage(context.Background(), "a.png")
		if err != nil || !res.Truncated || len(res.Data) != MaxImageBytes {
			t.Fatalf("res truncated=%v len=%d err=%v", res.Truncated, len(res.Data), err)
		}
	})

	t.Run("handler without image support and parent paths are refused", func(t *testing.T) {
		client := start(t, &stubHandler{})
		if _, err := client.ReadImage(context.Background(), "a.png"); !errors.Is(err, ErrBoundaryUnconfigured) {
			t.Fatalf("err = %v, want ErrBoundaryUnconfigured", err)
		}
		client = start(t, &imageStubHandler{})
		if _, err := client.ReadImage(context.Background(), "../a.png"); !errors.Is(err, ErrBoundaryDenied) {
			t.Fatalf("err = %v, want ErrBoundaryDenied", err)
		}
	})
}
