package subtitle

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/mmzim/mkvauto/internal/tools"
)

// PP-OCR (PaddleOCR's text line model, as RapidOCR ships it) runs on ONNX
// Runtime. Neither is carried in mkvauto: both are downloaded on first
// use into the cache folder. ONNX Runtime comes from its official PyPI
// wheel, which holds the plain C library (onnxruntime_go needs 1.31 or
// newer); the Python parts of the wheel are not used.
const (
	ortVersion = "1.31.0"
	ppocrInput = "x"
	// ppocrHeight is the height the model reads lines at.
	ppocrHeight = 48
	// ppocrBorder is the white margin around a line for this model: a
	// large one makes the letters small once scaled to ppocrHeight.
	ppocrBorder = 4
)

// ortWheels are the ONNX Runtime wheels per CPU architecture.
var ortWheels = map[string]tools.Remote{
	"amd64": {
		Name: "onnxruntime-" + ortVersion + "-x86_64.whl",
		URL: "https://files.pythonhosted.org/packages/6c/44/" +
			"1e9e762b95b7da0a8424913a1ed7c38cdaf88624a3c41ddba24ebac88bc9/" +
			"onnxruntime-1.31.0-cp312-cp312-manylinux_2_28_x86_64.whl",
		Size:   23760984,
		SHA256: "5e129d6c56abd53e659cb70f00a108d6824086470ff99c2e47a82e5786563db3",
	},
	"arm64": {
		Name: "onnxruntime-" + ortVersion + "-aarch64.whl",
		URL: "https://files.pythonhosted.org/packages/53/1a/" +
			"561b43ca1536d9e81d1785bb8a1a260a9e314ef6d04976ba0411c652bda1/" +
			"onnxruntime-1.31.0-cp312-cp312-manylinux_2_28_aarch64.whl",
		Size:   21420804,
		SHA256: "35758d7606d578ec5b9d65f6e8a1f488013194c3f6097038a3223cb26d35ef9a",
	},
}

// ppocrModel is PP-OCRv6's small multilingual line model.
var ppocrModel = tools.Remote{
	Name: "PP-OCRv6_rec_small.onnx",
	URL: "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/" +
		"v3.10.0/onnx/PP-OCRv6/rec/PP-OCRv6_rec_small.onnx",
	Size:   21234383,
	SHA256: "6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884",
}

// ortOnce starts ONNX Runtime once per process: its environment is global.
var (
	ortOnce sync.Once
	ortErr  error
)

// ppocr reads lines of text with PP-OCR.
type ppocr struct {
	session    *ort.DynamicAdvancedSession
	output     string
	characters []string
}

// loadPPOCR downloads ONNX Runtime and the model when missing and opens
// the model on threads CPU threads (0: ONNX Runtime's choice).
func loadPPOCR(ctx context.Context, cache string, threads int,
	progress tools.Progress) (*ppocr, error) {
	wheel, ok := ortWheels[runtime.GOARCH]
	if !ok {
		return nil, fmt.Errorf("no ONNX Runtime for %s", runtime.GOARCH)
	}
	dir := filepath.Join(cache, "ocr")
	library := filepath.Join(dir, "libonnxruntime.so."+ortVersion)
	if _, err := os.Stat(library); err != nil {
		wheelPath, err := tools.Fetch(ctx, wheel, dir, progress)
		if err != nil {
			return nil, err
		}
		err = tools.ExtractZipFile(wheelPath,
			"onnxruntime/capi/libonnxruntime.so."+ortVersion, library)
		if err := errors.Join(err, os.Remove(wheelPath)); err != nil {
			return nil, fmt.Errorf("unpack ONNX Runtime: %w", err)
		}
	}
	model, err := tools.Fetch(ctx, ppocrModel, dir, progress)
	if err != nil {
		return nil, err
	}
	ortOnce.Do(func() {
		ort.SetSharedLibraryPath(library)
		ortErr = ort.InitializeEnvironment(
			ort.WithLogLevelError())
	})
	if ortErr != nil {
		return nil, fmt.Errorf("start ONNX Runtime: %w", ortErr)
	}
	return openPPOCR(model, threads)
}

// openPPOCR opens the model and reads its character list.
func openPPOCR(model string, threads int) (*ppocr, error) {
	metadata, err := ort.GetModelMetadata(model)
	if err != nil {
		return nil, fmt.Errorf("read PP-OCR model: %w", err)
	}
	list, found, err := metadata.LookupCustomMetadataMap("character")
	err = errors.Join(err, metadata.Destroy())
	if err != nil || !found {
		return nil, fmt.Errorf("PP-OCR model has no character list: %w", err)
	}
	_, outputs, err := ort.GetInputOutputInfo(model)
	if err != nil || len(outputs) != 1 {
		return nil, fmt.Errorf("read PP-OCR model outputs: %w", err)
	}
	options, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("PP-OCR options: %w", err)
	}
	defer options.Destroy()
	if threads > 0 {
		if err := options.SetIntraOpNumThreads(threads); err != nil {
			return nil, fmt.Errorf("PP-OCR threads: %w", err)
		}
	}
	session, err := ort.NewDynamicAdvancedSession(model,
		[]string{ppocrInput}, []string{outputs[0].Name}, options)
	if err != nil {
		return nil, fmt.Errorf("open PP-OCR model: %w", err)
	}
	// Index 0 is the CTC blank and the last index a space, as in RapidOCR.
	characters := append([]string{""}, strings.Split(list, "\n")...)
	return &ppocr{session: session, output: outputs[0].Name,
		characters: append(characters, " ")}, nil
}

// close releases the model.
func (p *ppocr) close() error {
	return p.session.Destroy()
}

// read reads one line of text.
func (p *ppocr) read(ink *image.Gray) (string, error) {
	pixels, width := ppocrPixels(withBorder(ink, ppocrBorder))
	input, err := ort.NewTensor(ort.NewShape(1, 3, ppocrHeight,
		int64(width)), pixels)
	if err != nil {
		return "", fmt.Errorf("PP-OCR input: %w", err)
	}
	defer input.Destroy()
	outputs := []ort.Value{nil}
	if err := p.session.Run([]ort.Value{input}, outputs); err != nil {
		return "", fmt.Errorf("PP-OCR: %w", err)
	}
	defer outputs[0].Destroy()
	scores, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return "", errors.New("PP-OCR: unexpected output type")
	}
	shape := scores.GetShape()
	if len(shape) != 3 || int(shape[2]) != len(p.characters) {
		return "", fmt.Errorf("PP-OCR: output shape %v for %d characters",
			shape, len(p.characters))
	}
	return ctcDecode(scores.GetData(), int(shape[1]), p.characters), nil
}

// ppocrPixels scales a line to ppocrHeight (bilinear, keeping its shape)
// and returns it as the model's input: three equal channels, each pixel
// mapped from 0..255 to -1..1.
func ppocrPixels(line *image.Gray) ([]float32, int) {
	bounds := line.Bounds()
	scale := float64(ppocrHeight) / float64(bounds.Dy())
	width := max(1, int(math.Ceil(float64(bounds.Dx())*scale)))
	plane := make([]float32, ppocrHeight*width)
	for y := 0; y < ppocrHeight; y++ {
		sourceY := clamp((float64(y)+0.5)/scale-0.5, float64(bounds.Dy()-1))
		top := int(sourceY)
		bottom := min(top+1, bounds.Dy()-1)
		down := sourceY - float64(top)
		for x := 0; x < width; x++ {
			sourceX := clamp((float64(x)+0.5)/scale-0.5,
				float64(bounds.Dx()-1))
			left := int(sourceX)
			right := min(left+1, bounds.Dx()-1)
			across := sourceX - float64(left)
			pixel := func(px, py int) float64 {
				return float64(line.Pix[line.PixOffset(bounds.Min.X+px,
					bounds.Min.Y+py)])
			}
			value := (pixel(left, top)*(1-across)+pixel(right, top)*across)*
				(1-down) + (pixel(left, bottom)*(1-across)+
				pixel(right, bottom)*across)*down
			plane[y*width+x] = float32(value/127.5 - 1)
		}
	}
	pixels := make([]float32, 0, 3*len(plane))
	for range 3 {
		pixels = append(pixels, plane...)
	}
	return pixels, width
}

// clamp limits value to 0..highest.
func clamp(value, highest float64) float64 {
	return math.Max(0, math.Min(value, highest))
}

// ctcDecode reads the model's scores greedily: the best character of each
// step, dropping blanks and repeats.
func ctcDecode(scores []float32, steps int, characters []string) string {
	classes := len(characters)
	var text strings.Builder
	previous := -1
	for step := range steps {
		row := scores[step*classes : (step+1)*classes]
		best := 0
		for class, score := range row {
			if score > row[best] {
				best = class
			}
		}
		if best != previous && best != 0 {
			text.WriteString(characters[best])
		}
		previous = best
	}
	return strings.Join(strings.Fields(text.String()), " ")
}
