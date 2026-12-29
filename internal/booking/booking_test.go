package booking

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"
)

var day = time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)

func hours(from, to int) Slot {
	return Slot{day.Add(time.Duration(from) * time.Hour), day.Add(time.Duration(to) * time.Hour)}
}

func TestFreeSlots(t *testing.T) {
	window := hours(0, 24)
	cases := []struct {
		name string
		busy []Slot
		want []Slot
	}{
		{"quai vide", nil, []Slot{window}},
		{"une escale au milieu", []Slot{hours(8, 12)}, []Slot{hours(0, 8), hours(12, 24)}},
		{"escales qui se suivent", []Slot{hours(8, 12), hours(12, 14)}, []Slot{hours(0, 8), hours(14, 24)}},
		{"débute avant la période", []Slot{hours(-5, 3)}, []Slot{hours(3, 24)}},
		{"finit après la période", []Slot{hours(20, 30)}, []Slot{hours(0, 20)}},
		{"période entièrement prise", []Slot{hours(-1, 25)}, []Slot{}},
		{"escale contenue dans une autre", []Slot{hours(2, 10), hours(3, 5)}, []Slot{hours(0, 2), hours(10, 24)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FreeSlots(window, c.busy); !reflect.DeepEqual(got, c.want) {
				t.Errorf("obtenu %v, attendu %v", got, c.want)
			}
		})
	}
}

// Quelles que soient les escales, libre + occupé = période entière.
func TestFreeSlotsCouvreToutLeTemps(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 500 {
		var busy []Slot
		var taken time.Duration
		cursor := 0
		for cursor < 40 {
			start := cursor + rng.IntN(5)
			end := start + 1 + rng.IntN(6)
			if end > 48 {
				break
			}
			busy = append(busy, hours(start, end))
			taken += hours(start, end).Duration()
			cursor = end
		}
		for _, f := range FreeSlots(hours(0, 48), busy) {
			if f.Duration() <= 0 {
				t.Fatalf("créneau vide : %v", f)
			}
			taken += f.Duration()
		}
		if taken != 48*time.Hour {
			t.Fatalf("total %v pour %v", taken, busy)
		}
	}
}

func TestValidIMO(t *testing.T) {
	for imo, want := range map[string]bool{
		"9074729": true, "9074728": false, "907472": false, "90747290": false, "907472a": false, "": false,
	} {
		if got := ValidIMO(imo); got != want {
			t.Errorf("ValidIMO(%q) = %v", imo, got)
		}
	}
}

func request() Request {
	return Request{Client: "test", IdempotencyKey: "cle-de-test-1", BerthID: 1, Slot: hours(8, 16),
		Ship: Ship{IMO: "9074729", Name: "Navire", LengthCM: 18000, DraftCM: 900}}
}

func TestValidate(t *testing.T) {
	if err := request().Validate(); err != nil {
		t.Fatalf("demande correcte refusée : %v", err)
	}
	for name, change := range map[string]func(*Request){
		"clé trop courte":    func(r *Request) { r.IdempotencyKey = "abc" },
		"quai négatif":       func(r *Request) { r.BerthID = -1 },
		"OMI incorrect":      func(r *Request) { r.Ship.IMO = "1234568" },
		"nom vide":           func(r *Request) { r.Ship.Name = "" },
		"longueur nulle":     func(r *Request) { r.Ship.LengthCM = 0 },
		"fin avant début":    func(r *Request) { r.Slot = hours(5, 4) },
		"escale trop brève":  func(r *Request) { r.Slot.End = r.Slot.Start.Add(time.Minute) },
		"escale trop longue": func(r *Request) { r.Slot = hours(0, 24*15) },
	} {
		t.Run(name, func(t *testing.T) {
			r := request()
			change(&r)
			var v *ValidationError
			if err := r.Validate(); !errors.As(err, &v) {
				t.Errorf("erreur de validation attendue, obtenu %v", err)
			}
		})
	}
}
