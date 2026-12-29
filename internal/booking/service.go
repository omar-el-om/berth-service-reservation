package booking

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// Store est la source de vérité. Reserve doit être atomique : si deux demandes
// se chevauchent, une seule réussit et l'autre reçoit ErrSlotTaken.
type Store interface {
	Berths(ctx context.Context, minLengthCM, minDepthCM int32) ([]Berth, error)
	// FreeBerths renvoie les quais libres et adaptés, du plus juste au plus grand.
	FreeBerths(ctx context.Context, ship Ship, slot Slot) ([]int64, error)
	Busy(ctx context.Context, berthID int64, window Slot) ([]Slot, error)
	Reserve(ctx context.Context, req Request) (Event, error)
	// Find renvoie la réservation déjà créée avec cette clé, ou ErrNotFound.
	Find(ctx context.Context, client, idempotencyKey string) (Reservation, error)
	Get(ctx context.Context, client, id string) (Reservation, error)
	Cancel(ctx context.Context, client, id string) (Event, error)
}

// Cache accélère les lectures. Il peut être en panne ou en retard sans risque :
// il ne décide jamais d'une réservation.
type Cache interface {
	Availability(ctx context.Context, berthID int64, window Slot,
		load func(context.Context) ([]Slot, error)) ([]Slot, error)
	// Invalidate rend obsolète tout ce qui a été lu avant cette version du quai.
	Invalidate(ctx context.Context, berthID, version int64) error
}

type Service struct {
	store Store
	cache Cache
	log   *slog.Logger
	now   func() time.Time
}

func NewService(store Store, cache Cache, log *slog.Logger) *Service {
	return &Service{store: store, cache: cache, log: log, now: time.Now}
}

func (s *Service) Berths(ctx context.Context, minLengthCM, minDepthCM int32) ([]Berth, error) {
	return s.store.Berths(ctx, max(0, minLengthCM), max(0, minDepthCM))
}

func (s *Service) Availability(ctx context.Context, berthID int64, window Slot) ([]Slot, error) {
	if err := ValidateWindow(window); err != nil {
		return nil, err
	}
	return s.cache.Availability(ctx, berthID, window, func(ctx context.Context) ([]Slot, error) {
		busy, err := s.store.Busy(ctx, berthID, window)
		if err != nil {
			return nil, err
		}
		return FreeSlots(window, busy), nil
	})
}

func (s *Service) Reserve(ctx context.Context, req Request) (Reservation, error) {
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		return Reservation{}, err
	}

	// Une demande déjà traitée est rejouée avant toute autre vérification : elle
	// reste valable même si le créneau a commencé entre-temps.
	existing, err := s.store.Find(ctx, req.Client, req.IdempotencyKey)
	if err == nil {
		return replay(existing, req)
	}
	if !errors.Is(err, ErrNotFound) {
		return Reservation{}, err
	}
	if req.Slot.Start.Before(s.now()) {
		return Reservation{}, invalid("slot.start", "ne peut pas être dans le passé")
	}

	if req.BerthID != 0 {
		return s.reserveOn(ctx, req, req.BerthID)
	}
	candidates, err := s.store.FreeBerths(ctx, req.Ship, req.Slot)
	if err != nil {
		return Reservation{}, err
	}
	for _, id := range candidates {
		// Un quai libre à l'instant peut être pris avant nous : on passe au suivant.
		r, err := s.reserveOn(ctx, req, id)
		if !errors.Is(err, ErrSlotTaken) {
			return r, err
		}
	}
	return Reservation{}, ErrNoBerthAvailable
}

func (s *Service) reserveOn(ctx context.Context, req Request, berthID int64) (Reservation, error) {
	wanted := req
	wanted.BerthID = berthID
	event, err := s.store.Reserve(ctx, wanted)
	if errors.Is(err, ErrIdempotencyMismatch) {
		// La même demande est arrivée deux fois en même temps : l'autre a gagné.
		existing, findErr := s.store.Find(ctx, req.Client, req.IdempotencyKey)
		if findErr != nil {
			return Reservation{}, findErr
		}
		return replay(existing, req)
	}
	if err != nil {
		return Reservation{}, err
	}
	s.invalidate(ctx, event)
	return event.Reservation, nil
}

func replay(existing Reservation, req Request) (Reservation, error) {
	sameBerth := req.BerthID == 0 || req.BerthID == existing.BerthID
	sameSlot := existing.Slot.Start.Equal(req.Slot.Start) && existing.Slot.End.Equal(req.Slot.End)
	if !sameBerth || !sameSlot || existing.Ship != req.Ship {
		return Reservation{}, ErrIdempotencyMismatch
	}
	return existing, nil
}

func (s *Service) Get(ctx context.Context, client, id string) (Reservation, error) {
	return s.store.Get(ctx, client, id)
}

func (s *Service) Cancel(ctx context.Context, client, id string) (Reservation, error) {
	event, err := s.store.Cancel(ctx, client, id)
	if err != nil {
		return Reservation{}, err
	}
	s.invalidate(ctx, event)
	return event.Reservation, nil
}

// OnEvent est appelé pour chaque changement validé en base, y compris ceux des
// autres instances. L'invalidation a donc lieu même si l'instance qui a écrit
// s'est arrêtée juste après sa transaction.
func (s *Service) OnEvent(ctx context.Context, event Event) { s.invalidate(ctx, event) }

func (s *Service) invalidate(ctx context.Context, event Event) {
	if err := s.cache.Invalidate(ctx, event.Reservation.BerthID, event.BerthVersion); err != nil {
		s.log.WarnContext(ctx, "cache non invalidé, il expirera seul",
			"berth", event.Reservation.BerthID, "error", err)
	}
}
