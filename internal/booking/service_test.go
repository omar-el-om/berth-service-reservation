package booking

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

// fakeStore simule un quai pris par quelqu'un d'autre juste avant nous.
type fakeStore struct {
	Store
	candidates []int64
	taken      map[int64]bool
	saved      map[string]Reservation
}

func (f *fakeStore) FreeBerths(context.Context, Ship, Slot) ([]int64, error) {
	return f.candidates, nil
}

func (f *fakeStore) Find(_ context.Context, _, key string) (Reservation, error) {
	if r, ok := f.saved[key]; ok {
		return r, nil
	}
	return Reservation{}, ErrNotFound
}

func (f *fakeStore) Reserve(_ context.Context, r Request) (Event, error) {
	if f.taken[r.BerthID] {
		return Event{}, ErrSlotTaken
	}
	res := Reservation{ID: "r1", BerthID: r.BerthID, Ship: r.Ship, Slot: r.Slot, Status: Confirmed}
	f.saved[r.IdempotencyKey] = res
	return Event{Reservation: res, BerthVersion: 1}, nil
}

type brokenCache struct{ Cache }

func (brokenCache) Invalidate(context.Context, int64, int64) error {
	return errors.New("redis en panne")
}

func newTestService(f *fakeStore) *Service {
	f.saved = map[string]Reservation{}
	s := NewService(f, brokenCache{}, slog.New(slog.DiscardHandler))
	s.now = func() time.Time { return day }
	return s
}

func TestQuaiChoisiPasseAuSuivantSiPris(t *testing.T) {
	s := newTestService(&fakeStore{candidates: []int64{3, 4, 5}, taken: map[int64]bool{3: true}})
	r := request()
	r.BerthID = 0
	got, err := s.Reserve(context.Background(), r)
	if err != nil || got.BerthID != 4 {
		t.Fatalf("quai 4 attendu, obtenu %d, %v", got.BerthID, err)
	}
}

func TestAucunQuaiLibre(t *testing.T) {
	s := newTestService(&fakeStore{candidates: []int64{3}, taken: map[int64]bool{3: true}})
	r := request()
	r.BerthID = 0
	if _, err := s.Reserve(context.Background(), r); !errors.Is(err, ErrNoBerthAvailable) {
		t.Fatalf("obtenu %v", err)
	}
}

func TestDemandeRepetee(t *testing.T) {
	s := newTestService(&fakeStore{})
	ctx := context.Background()
	first, err := s.Reserve(ctx, request())
	if err != nil {
		t.Fatal(err)
	}
	// Le client réessaie après le début de l'escale : même réponse.
	s.now = func() time.Time { return day.Add(9 * time.Hour) }
	again, err := s.Reserve(ctx, request())
	if err != nil || again.ID != first.ID {
		t.Fatalf("même réservation attendue, obtenu %v, %v", again, err)
	}
	other := request()
	other.Slot = hours(20, 23)
	if _, err := s.Reserve(ctx, other); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("obtenu %v", err)
	}
}

func TestReservationDansLePasse(t *testing.T) {
	s := newTestService(&fakeStore{})
	s.now = func() time.Time { return day.Add(48 * time.Hour) }
	var v *ValidationError
	if _, err := s.Reserve(context.Background(), request()); !errors.As(err, &v) {
		t.Fatalf("obtenu %v", err)
	}
}
