// Package booking contient les règles métier. Il ne connaît ni PostgreSQL, ni
// Redis, ni gRPC : on peut le lire et le tester seul.
package booking

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound            = errors.New("introuvable")
	ErrSlotTaken           = errors.New("ce créneau est déjà réservé")
	ErrNoBerthAvailable    = errors.New("aucun quai adapté n'est libre sur cette période")
	ErrShipTooLarge        = errors.New("le navire est trop long ou trop profond pour ce quai")
	ErrIdempotencyMismatch = errors.New("cette clé a déjà servi pour une autre demande")
)

// ValidationError signale une demande incorrecte.
type ValidationError struct{ Field, Reason string }

func (e *ValidationError) Error() string { return e.Field + " : " + e.Reason }

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Reason: fmt.Sprintf(format, args...)}
}

type Status string

const (
	Confirmed Status = "confirmed"
	Cancelled Status = "cancelled"
)

const (
	minStay   = 30 * time.Minute
	maxStay   = 14 * 24 * time.Hour
	maxWindow = 92 * 24 * time.Hour
)

type Berth struct {
	ID       int64
	Name     string
	LengthCM int32
	DepthCM  int32
}

func (b Berth) Fits(s Ship) bool { return s.LengthCM <= b.LengthCM && s.DraftCM <= b.DepthCM }

type Ship struct {
	IMO      string
	Name     string
	LengthCM int32
	DraftCM  int32
}

// Slot est une période [Start, End[.
type Slot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (s Slot) Duration() time.Duration { return s.End.Sub(s.Start) }

type Reservation struct {
	ID        string
	Client    string
	BerthID   int64
	Ship      Ship
	Slot      Slot
	Status    Status
	CreatedAt time.Time
}

type Event struct {
	Reservation  Reservation
	BerthVersion int64
}

type Request struct {
	Client         string
	IdempotencyKey string
	BerthID        int64 // 0 : choisi par le service
	Ship           Ship
	Slot           Slot
}

// Normalize arrondit à la microseconde, la précision de PostgreSQL. Sans cela,
// une demande répétée semblerait différente de celle qui est enregistrée.
func (r Request) Normalize() Request {
	r.Slot.Start = r.Slot.Start.UTC().Truncate(time.Microsecond)
	r.Slot.End = r.Slot.End.UTC().Truncate(time.Microsecond)
	return r
}

func (r Request) Validate() error {
	switch {
	case len(r.IdempotencyKey) < 8 || len(r.IdempotencyKey) > 64:
		return invalid("idempotency_key", "entre 8 et 64 caractères")
	case r.BerthID < 0:
		return invalid("berth_id", "ne peut pas être négatif")
	case !ValidIMO(r.Ship.IMO):
		return invalid("ship.imo", "numéro OMI incorrect")
	case r.Ship.Name == "" || len(r.Ship.Name) > 100:
		return invalid("ship.name", "entre 1 et 100 caractères")
	case r.Ship.LengthCM <= 0 || r.Ship.DraftCM <= 0:
		return invalid("ship", "la longueur et le tirant d'eau doivent être positifs")
	case r.Slot.Duration() < minStay:
		return invalid("slot", "durée minimale : %s", minStay)
	case r.Slot.Duration() > maxStay:
		return invalid("slot", "durée maximale : %d jours", int(maxStay.Hours()/24))
	}
	return nil
}

// ValidIMO vérifie la clé de contrôle : 9074729 -> 9x7+0x6+7x5+4x4+7x3+2x2 = 139.
func ValidIMO(imo string) bool {
	if len(imo) != 7 {
		return false
	}
	sum := 0
	for i, c := range []byte(imo) {
		if c < '0' || c > '9' {
			return false
		}
		if i < 6 {
			sum += int(c-'0') * (7 - i)
		}
	}
	return sum%10 == int(imo[6]-'0')
}

func ValidateWindow(w Slot) error {
	if w.Duration() <= 0 {
		return invalid("window", "la fin doit suivre le début")
	}
	if w.Duration() > maxWindow {
		return invalid("window", "%d jours maximum", int(maxWindow.Hours()/24))
	}
	return nil
}

// FreeSlots renvoie les trous entre des créneaux occupés, triés par début.
func FreeSlots(window Slot, busy []Slot) []Slot {
	free := []Slot{}
	cursor := window.Start
	for _, b := range busy {
		if b.Start.After(cursor) {
			free = append(free, Slot{cursor, b.Start})
		}
		if b.End.After(cursor) {
			cursor = b.End
		}
	}
	if cursor.Before(window.End) {
		free = append(free, Slot{cursor, window.End})
	}
	return free
}
