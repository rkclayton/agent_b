package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	"harness/internal/frame"
	"harness/internal/session"
)

const pictureLimit = 2048

var pictureRenderer = make(chan struct{}, 1)

func illustrationSchema() map[string]any {
	names := "crop, resize, rotate, box, arrow, label, blur, block, side_by_side"
	return map[string]any{"type": "array", "maxItems": 12, "description": "Apply these edits in order. Use x, y, width and height for a region or resize; x2 and y2 for the end of an arrow; degrees for rotation (90, 180, 270). For two to four pictures begin with side_by_side.", "items": map[string]any{"type": "object", "required": []string{"operation"}, "properties": map[string]any{
		"operation": map[string]any{"type": "string", "description": names},
		"x":         map[string]string{"type": "integer", "description": "Left edge or arrow start, in pixels."},
		"y":         map[string]string{"type": "integer", "description": "Top edge or arrow start, in pixels."},
		"width":     map[string]string{"type": "integer", "description": "Region or output width in pixels."},
		"height":    map[string]string{"type": "integer", "description": "Region or output height in pixels."},
		"x2":        map[string]string{"type": "integer", "description": "Arrow tip horizontal position in pixels."},
		"y2":        map[string]string{"type": "integer", "description": "Arrow tip vertical position in pixels."},
		"degrees":   map[string]string{"type": "integer", "description": "Clockwise rotation in quarter turns, expressed in degrees."},
		"text":      map[string]any{"type": "string", "maxLength": 100, "description": "Text to draw for a label."},
		"color":     map[string]any{"type": "string", "description": "RGB hex, for example #ec2832."},
	}}}
}

func isIllustrationEdit(pictures []any, replacement bool) bool {
	if !replacement || len(pictures) != 1 {
		return false
	}
	name, _ := pictures[0].(string)
	return strings.HasPrefix(filepath.Base(name), "illustration-") && strings.EqualFold(filepath.Ext(name), ".svg")
}

func (i *Image) illustrate(ctx context.Context, item *session.Session, args map[string]any, count int, pictures []any, result *imageRun) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if args["symbols"] == true {
		return "Diagram symbols: " + strings.Join(frame.DiagramIconNames(), ", "), nil
	}
	if count != 1 {
		return "", errors.New("create one local picture per call")
	}
	if !item.ReserveGeneratedImages(1) {
		return "", errors.New("picture limit is eight per run")
	}
	committed := false
	defer func() {
		if !committed {
			item.ReleaseGeneratedImages(1)
		}
	}()
	var svg string
	var raster []byte
	var width, height int
	if raw, _ := args["svg"].(string); raw != "" {
		if len(pictures) > 0 {
			if !isIllustrationEdit(pictures, true) {
				return "", errors.New("provide the saved SVG to revise, or omit pictures")
			}
			source := pictures[0].(string)
			root, err := item.ReadRoot(source)
			if err != nil {
				return "", err
			}
			if _, err = resolveForSessionTool(ctx, item, root, source); err != nil {
				return "", err
			}
		}
		width, height = 960, 640
		if size := stringArg(args, "size"); size != "" {
			if _, err := fmt.Sscanf(size, "%dx%d", &width, &height); err != nil {
				return "", errors.New("use width x height such as 960x640")
			}
		}
		if !validPictureSize(width, height) {
			return "", errors.New("use dimensions from 1 to 2048 pixels")
		}
		clean, err := frame.CleanPictureSVG(raw, width, height)
		if err != nil {
			return "", err
		}
		if i.rasterize == nil {
			return "", errors.New("the local picture renderer is unavailable")
		}
		select {
		case pictureRenderer <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		raster, err = i.rasterize(ctx, clean, width, height)
		<-pictureRenderer
		if err != nil {
			return "", err
		}
		config, err := png.DecodeConfig(bytes.NewReader(raster))
		if err != nil || config.Width != width || config.Height != height {
			return "", errors.New("the renderer did not return a PNG at the requested size")
		}
		svg = clean
	} else {
		var edits []pictureEdit
		raw, _ := json.Marshal(args["edits"])
		if len(raw) > 8192 || json.Unmarshal(raw, &edits) != nil || len(edits) == 0 || len(edits) > 12 {
			return "", errors.New("send SVG to draw, or send one to twelve edits with pictures")
		}
		if args["pictures"] == nil {
			pictures = item.RecentImagePaths()
		}
		if len(pictures) < 1 || len(pictures) > 4 {
			return "", errors.New("select one to four pictures")
		}
		inputs, err := imageInputs(ctx, item, pictures)
		if err != nil {
			return "", err
		}
		images := make([]image.Image, 0, len(inputs))
		pixels := 0
		for _, input := range inputs {
			config, _, err := image.DecodeConfig(bytes.NewReader(input.Data))
			if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 {
				return "", errors.New("select raster images up to 4096 pixels per side")
			}
			pixels += config.Width * config.Height
			if pixels > 16<<20 {
				return "", errors.New("select up to 16 megapixels across the source images")
			}
			source, _, err := image.Decode(bytes.NewReader(input.Data))
			if err != nil {
				return "", err
			}
			images = append(images, source)
		}
		rendered, err := editPictures(ctx, images, edits)
		if err != nil {
			return "", err
		}
		width, height = rendered.Bounds().Dx(), rendered.Bounds().Dy()
		var buffer bytes.Buffer
		if err = png.Encode(&buffer, rendered); err != nil {
			return "", err
		}
		raster = buffer.Bytes()
	}
	var id [8]byte
	_, err := rand.Read(id[:])
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("illustration-%x", id)
	files := []string{}
	var written []string
	save := func(ext, mime string, body []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		base := name + ext
		root, err := item.WriteRoot(base)
		if err != nil {
			return err
		}
		path, err := Resolve(root, base)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		written = append(written, path)
		_, writeErr := f.Write(body)
		if err = errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
		record := imageOutput(base, mime, body)
		record["width"], record["height"] = width, height
		if ext == ".svg" {
			record["kind"], record["editable"] = "illustration", true
		}
		result.files = append(result.files, record)
		files = append(files, base)
		return nil
	}
	if svg != "" {
		err = save(".svg", "image/svg+xml", []byte(svg))
	}
	if err == nil {
		err = save(".png", "image/png", raster)
	}
	if err != nil {
		for _, path := range written {
			_ = os.Remove(path)
		}
		return "", err
	}
	if svg != "" {
		result.illustrationPath = name + ".svg"
	}
	committed = true
	return fmt.Sprintf("saved pictures: %s (%d×%d pixels)", strings.Join(files, ", "), width, height), nil
}

type pictureEdit struct {
	Operation, Text, Color               string
	X, Y, X2, Y2, Width, Height, Degrees int
}

func validPictureSize(width, height int) bool {
	return width > 0 && height > 0 && width <= pictureLimit && height <= pictureLimit
}

func editPictures(ctx context.Context, images []image.Image, edits []pictureEdit) (*image.NRGBA, error) {
	if len(images) == 0 || len(edits) == 0 {
		return nil, errors.New("select an image and its edits")
	}
	var current *image.NRGBA
	if edits[0].Operation == "side_by_side" {
		if len(images) < 2 {
			return nil, errors.New("side by side needs two to four pictures")
		}
		width := pictureLimit / len(images)
		largest := 0
		for _, source := range images {
			largest = max(largest, source.Bounds().Dx())
		}
		width = min(width, largest)
		height := 0
		for _, source := range images {
			height = max(height, min(pictureLimit, source.Bounds().Dy()*width/max(1, source.Bounds().Dx())))
		}
		current = image.NewNRGBA(image.Rect(0, 0, width*len(images), height))
		for index, source := range images {
			w, h := fitPicture(source.Bounds(), width, height)
			target := image.Rect(index*width+(width-w)/2, (height-h)/2, index*width+(width+w)/2, (height+h)/2)
			xdraw.CatmullRom.Scale(current, target, source, source.Bounds(), draw.Over, nil)
		}
		edits = edits[1:]
	} else {
		if len(images) != 1 {
			return nil, errors.New("begin with side_by_side when using several pictures")
		}
		first := images[0]
		w, h := fitPicture(first.Bounds(), pictureLimit, pictureLimit)
		if edits[0].Operation == "crop" {
			crop := pictureRegion(edits[0], first.Bounds())
			if crop.Empty() {
				return nil, errors.New("choose a crop region inside the picture")
			}
			w, h = fitPicture(crop, pictureLimit, pictureLimit)
			current = scalePicture(first, crop, w, h)
			edits = edits[1:]
		} else {
			current = scalePicture(first, first.Bounds(), w, h)
		}
	}
	for _, edit := range edits {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bounds := current.Bounds()
		region := pictureRegion(edit, bounds)
		ink := picturePaint(edit.Color)
		switch edit.Operation {
		case "crop":
			if region.Empty() {
				return nil, errors.New("choose a crop region inside the picture")
			}
			current = scalePicture(current, region, region.Dx(), region.Dy())
		case "resize":
			if !validPictureSize(edit.Width, edit.Height) {
				return nil, errors.New("use dimensions from 1 to 2048 pixels")
			}
			current = scalePicture(current, bounds, edit.Width, edit.Height)
		case "rotate":
			angle := ((edit.Degrees % 360) + 360) % 360
			if angle%90 != 0 {
				return nil, errors.New("use a multiple of 90 degrees")
			}
			for ; angle > 0; angle -= 90 {
				s := current.Bounds()
				next := image.NewNRGBA(image.Rect(0, 0, s.Dy(), s.Dx()))
				for y := range s.Dy() {
					for x := range s.Dx() {
						next.SetNRGBA(s.Dy()-1-y, x, current.NRGBAAt(x, y))
					}
				}
				current = next
			}
		case "blur", "block", "box":
			if region.Empty() {
				return nil, errors.New("choose a region inside the picture")
			}
			switch edit.Operation {
			case "blur":
				small := scalePicture(current, region, max(1, region.Dx()/12), max(1, region.Dy()/12))
				xdraw.ApproxBiLinear.Scale(current, region, small, small.Bounds(), draw.Src, nil)
			case "block":
				draw.Draw(current, region, image.NewUniform(color.Black), image.Point{}, draw.Src)
			case "box":
				for _, edge := range []image.Rectangle{image.Rect(region.Min.X, region.Min.Y, region.Max.X, region.Min.Y+3), image.Rect(region.Min.X, region.Max.Y-3, region.Max.X, region.Max.Y), image.Rect(region.Min.X, region.Min.Y, region.Min.X+3, region.Max.Y), image.Rect(region.Max.X-3, region.Min.Y, region.Max.X, region.Max.Y)} {
					draw.Draw(current, edge.Intersect(region), image.NewUniform(ink), image.Point{}, draw.Src)
				}
			}
		case "arrow":
			start, end := clampPicturePoint(edit.X, edit.Y, bounds), clampPicturePoint(edit.X2, edit.Y2, bounds)
			linePicture(current, start, end, ink)
			angle := math.Atan2(float64(end.Y-start.Y), float64(end.X-start.X))
			for _, offset := range []float64{-.55, .55} {
				tip := image.Pt(end.X-int(15*math.Cos(angle+offset)), end.Y-int(15*math.Sin(angle+offset)))
				linePicture(current, tip, end, ink)
			}
		case "label":
			if len([]rune(edit.Text)) > 100 {
				return nil, errors.New("use at most 100 characters for a label")
			}
			at := clampPicturePoint(edit.X, edit.Y, bounds)
			d := font.Drawer{Dst: current, Src: image.NewUniform(ink), Face: basicfont.Face7x13, Dot: fixed.P(at.X, at.Y+12)}
			d.DrawString(edit.Text)
		default:
			return nil, fmt.Errorf("unknown image edit %q", edit.Operation)
		}
	}
	return current, nil
}

func scalePicture(source image.Image, region image.Rectangle, width, height int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	xdraw.CatmullRom.Scale(out, out.Bounds(), source, region, draw.Src, nil)
	return out
}
func fitPicture(bounds image.Rectangle, width, height int) (int, int) {
	s := min(1, float64(width)/float64(bounds.Dx()), float64(height)/float64(bounds.Dy()))
	return max(1, int(s*float64(bounds.Dx()))), max(1, int(s*float64(bounds.Dy())))
}
func pictureRegion(edit pictureEdit, bounds image.Rectangle) image.Rectangle {
	if edit.Width <= 0 || edit.Height <= 0 {
		return image.Rectangle{}
	}
	x, y := max(bounds.Min.X, min(edit.X, bounds.Max.X)), max(bounds.Min.Y, min(edit.Y, bounds.Max.Y))
	return image.Rect(x, y, x+min(edit.Width, bounds.Max.X-x), y+min(edit.Height, bounds.Max.Y-y))
}
func clampPicturePoint(x, y int, b image.Rectangle) image.Point {
	return image.Pt(max(b.Min.X, min(x, b.Max.X-1)), max(b.Min.Y, min(y, b.Max.Y-1)))
}
func picturePaint(value string) color.NRGBA {
	var rgb uint32
	if len(value) == 7 && value[0] == '#' {
		if _, err := fmt.Sscanf(value[1:], "%x", &rgb); err == nil {
			return color.NRGBA{R: byte(rgb >> 16), G: byte(rgb >> 8), B: byte(rgb), A: 255}
		}
	}
	return color.NRGBA{R: 233, G: 38, B: 49, A: 255}
}
func linePicture(target *image.NRGBA, a, b image.Point, ink color.NRGBA) {
	delta := b.Sub(a)
	n := max(1, int(math.Max(math.Abs(float64(delta.X)), math.Abs(float64(delta.Y)))))
	for i := 0; i <= n; i++ {
		x, y := a.X+delta.X*i/n, a.Y+delta.Y*i/n
		draw.Draw(target, image.Rect(x-1, y-1, x+2, y+2), image.NewUniform(ink), image.Point{}, draw.Src)
	}
}
