package design

import (
	"image"
	"os"
	"testing"
)

// On the sample coffee design the queen put the dark band at 540; it starts
// at 632. Snapping finds the real edge; the plain hero/nav gap is cut in
// whitespace.
func TestSnapAndMeasureCoffee(t *testing.T) {
	b, err := os.ReadFile("../../samples/designs/coffee.png")
	if err != nil {
		t.Skip("sample design missing")
	}
	img, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	y := SnapBoundary(img, 540, 120, 120, 960)
	if y < 625 || y > 640 {
		t.Fatalf("dark band edge at %d", y)
	}
	m := MeasureSection(Crop(img, image.Rect(0, y, 1280, 1052)))
	if Nearest(m.Background, []string{"#6b3a22"}, 12) != "#6b3a22" {
		t.Fatalf("band background %s", m.Background)
	}
	if m.ContentLeft < 60 || m.ContentLeft > 100 || m.ContentRight < 1180 || m.ContentRight > 1220 {
		t.Fatalf("content box %+v", m)
	}
	t.Logf("%s", m)
}

func TestLayoutCoffeeCards(t *testing.T) {
	b, err := os.ReadFile("../../samples/designs/coffee.png")
	if err != nil {
		t.Skip("sample design missing")
	}
	img, _ := Decode(b)
	crop := Crop(img, image.Rect(0, 632, 1280, 1052))
	m := MeasureSection(crop)
	rows := Layout(crop, m.Background)
	t.Logf("\n%s", DescribeLayout(rows))
	if len(rows) != 2 || len(rows[1].Columns) != 3 || rows[1].Columns[0].Left != 80 {
		t.Fatalf("rows %+v", rows)
	}
	moved := append([]Row(nil), rows...)
	c0 := rows[1].Columns[0]
	c0.Left = 120
	moved[1] = Row{Block: rows[1].Block, Columns: []Column{c0, rows[1].Columns[1], rows[1].Columns[2]}}
	if notes := CompareLayout(rows, moved, 6); len(notes) != 1 {
		t.Fatalf("notes %v", notes)
	}
}

// A large heading is one block, not one block per word.
func TestLayoutHeadingWords(t *testing.T) {
	b, err := os.ReadFile("../../samples/designs/saas.png")
	if err != nil {
		t.Skip("sample design missing")
	}
	img, _ := Decode(b)
	crop := Crop(img, image.Rect(0, 80, 1280, 693))
	m := MeasureSection(crop)
	rows := Layout(crop, m.Background)
	t.Logf("\n%s", DescribeLayout(rows))
	for _, r := range rows {
		if r.Bottom-r.Top < 90 && r.Bottom-r.Top > 30 && len(r.Columns) > 1 {
			t.Fatalf("heading row split into %d blocks: %+v", len(r.Columns), r)
		}
	}
}
