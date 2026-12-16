// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/appicon.go

package main

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// The app's icons in a theme's colour: an icon or the manifest asked for with ?c=7a4be8 has tether's
// blue replaced by that colour. Phones keep the icon the app was added to the home screen with.

const iconBlue = "2c6bed"

var iconColorRe = regexp.MustCompile(`^[0-9a-f]{6}$`)

// handleAppIcon serves an icon or the manifest in the colour asked for, and the file as it is without one.
func handleAppIcon(files http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := r.URL.Query().Get("c")
		data, err := webFS.ReadFile("assets/web" + path.Clean(r.URL.Path))
		if err != nil || !iconColorRe.MatchString(c) {
			files.ServeHTTP(w, r)
			return
		}
		switch path.Ext(r.URL.Path) {
		case ".webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
			data = regexp.MustCompile(`"(/icons/[^"]+)"`).ReplaceAll(data, []byte(`"$1?c=`+c+`"`))
		case ".svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			data = []byte(strings.ReplaceAll(string(data), "#"+iconBlue, "#"+c))
		case ".png":
			w.Header().Set("Content-Type", "image/png")
			if data, err = recolorIcon(data, c); err != nil {
				http.Error(w, "bad icon", http.StatusInternalServerError)
				return
			}
		default:
			files.ServeHTTP(w, r)
			return
		}
		w.Write(data)
	}
}

// recolorIcon replaces the blue of a blue and white PNG; the smoothed edges between the two keep
// their share of white.
func recolorIcon(data []byte, c string) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	from, _ := hex.DecodeString(iconBlue)
	to, err := hex.DecodeString(c)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	out := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			white := max(0, int(p.R)-int(from[0]))
			span := 255 - int(from[0]) // red is where the blue is furthest from white
			mix := func(v byte) uint8 { return uint8(int(v) + (255-int(v))*white/span) }
			out.SetNRGBA(x, y, color.NRGBA{mix(to[0]), mix(to[1]), mix(to[2]), p.A})
		}
	}
	var buf bytes.Buffer
	err = png.Encode(&buf, out)
	return buf.Bytes(), err
}
