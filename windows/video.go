package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"
)

const maxFrameBytes = 12 << 20

// Use MIME boundaries, not JPEG byte patterns (which may appear in metadata).
func frameReader(r io.Reader, contentType string) (*multipart.Reader, error) {
	typ, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(typ, "multipart/x-mixed-replace") || params["boundary"] == "" {
		return nil, errors.New("expected multipart MJPEG stream")
	}
	return multipart.NewReader(r, params["boundary"]), nil
}

func readFrame(r *multipart.Reader) ([]byte, error) {
	for {
		p, err := r.NextPart()
		if err != nil {
			return nil, err
		}
		typ, _, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if err != nil || typ != "image/jpeg" {
			return nil, errors.New("unexpected frame type")
		}
		n := -1
		if v := p.Header.Get("Content-Length"); v != "" {
			n, err = strconv.Atoi(v)
			if err != nil || n <= 0 || n > maxFrameBytes {
				return nil, errors.New("invalid frame length")
			}
		}
		var data []byte
		if n >= 0 {
			// Read exactly the advertised length so a static screen does not
			// wait for the next multipart boundary before it can be displayed.
			data = make([]byte, n)
			_, err = io.ReadFull(p, data)
		} else {
			data, err = io.ReadAll(io.LimitReader(p, maxFrameBytes+1))
		}
		if err != nil {
			return nil, err
		}
		if len(data) > maxFrameBytes || len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 || data[len(data)-2] != 0xff || data[len(data)-1] != 0xd9 {
			return nil, errors.New("incomplete or oversized JPEG frame")
		}

		return data, nil
	}
}

func decodeFrame(frame []byte) (image.Image, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(frame))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || int64(cfg.Width)*int64(cfg.Height) > 12000000 {
		return nil, fmt.Errorf("invalid image size %dx%d", cfg.Width, cfg.Height)
	}
	return jpeg.Decode(bytes.NewReader(frame))
}

func dibPixels(img image.Image) ([]byte, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+2] = rgba.Pix[i+2], rgba.Pix[i]
	}
	return rgba.Pix, w, h
}
