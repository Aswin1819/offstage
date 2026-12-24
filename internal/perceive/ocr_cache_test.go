package perceive

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/hexadecimil/offstage/internal/screen"
)

// fakeOCR replaces Tesseract with one that counts its runs.
func fakeOCR(t *testing.T, run func() ([]byte, error)) *int {
	t.Helper()
	n := 0
	oldRun, oldOK := runOCR, ocrInstalled
	frames = frameCache{}
	ocrInstalled = func() bool { return true }
	runOCR = func(context.Context, []byte, ...string) ([]byte, error) { n++; return run() }
	t.Cleanup(func() { runOCR, ocrInstalled, frames = oldRun, oldOK, frameCache{} })
	return &n
}

func ocrOf(data *[]byte, scale float64) Source {
	return NewOCR(func(screen.ShotOptions) (*screen.ShotResult, error) {
		return &screen.ShotResult{Data: *data, Scale: scale}, nil
	})
}

func TestOCRReadsAFrameOnce(t *testing.T) {
	tsv := []byte("5\t1\t1\t1\t1\t1\t10\t10\t40\t10\t95.0\tSave\n")
	runs := fakeOCR(t, func() ([]byte, error) { return tsv, nil })
	ctx := context.Background()
	data := []byte("frame a")
	for range 3 { // each call opens a new source, as a tool call does
		nodes, err := ocrOf(&data, 0.5).Nodes(ctx)
		if err != nil || len(nodes) != 1 || nodes[0].Name != "Save" || nodes[0].X != 60 {
			t.Fatalf("%v %+v", err, nodes) // X stays 60: a hit is not scaled twice
		}
	}
	if *runs != 1 {
		t.Errorf("%d runs for one frame, want 1", *runs)
	}
	data = []byte("frame b")
	if _, err := ocrOf(&data, 1).Nodes(ctx); err != nil || *runs != 2 {
		t.Errorf("a new frame: %d runs, %v", *runs, err)
	}
	for i := range maxFrames {
		data = []byte{byte(i)}
		ocrOf(&data, 1).Nodes(ctx)
	}
	if len(frames.reads) != maxFrames {
		t.Errorf("%d frames kept, want %d", len(frames.reads), maxFrames)
	}
	before := *runs
	data = []byte("frame a")
	if ocrOf(&data, 1).Nodes(ctx); *runs != before+1 {
		t.Error("the oldest frame was not dropped")
	}
}

func TestOCRFailureIsNotCached(t *testing.T) {
	fail := true
	runs := fakeOCR(t, func() ([]byte, error) {
		if fail {
			return nil, errors.New("killed")
		}
		return nil, nil
	})
	data := []byte("x")
	if _, err := ocrOf(&data, 1).Nodes(context.Background()); err == nil {
		t.Fatal("no error")
	}
	fail = false
	if _, err := ocrOf(&data, 1).Nodes(context.Background()); err != nil || *runs != 2 {
		t.Errorf("%v after %d runs", err, *runs)
	}
}

func TestInvertPNG(t *testing.T) {
	for name, alpha := range map[string]uint8{"opaque": 255, "translucent": 128} {
		img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
		for i := range img.Pix {
			img.Pix[i] = uint8(i * 10)
			if i%4 == 3 {
				img.Pix[i] = alpha
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		out, err := invertPNG(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		got, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		c := img.NRGBAAt(1, 1)
		want := color.NRGBA{255 - c.R, 255 - c.G, 255 - c.B, c.A}
		if g := color.NRGBAModel.Convert(got.At(1, 1)); g != want {
			t.Errorf("%s: %v, want %v", name, g, want)
		}
	}
}

func BenchmarkInvertPNG(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	for i := range img.Pix {
		img.Pix[i] = uint8(i / 5000)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := invertPNG(buf.Bytes()); err != nil {
			b.Fatal(err)
		}
	}
}
