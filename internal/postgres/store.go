// Package postgres enregistre les réservations.
package postgres

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/omar-el-om/berth-service-reservation/internal/booking"
)

//go:embed migrations/*.sql
var migrations embed.FS

const (
	channel       = "berth_events"
	migrationLock = 517_204

	codeExclusionViolation = "23P01"
	codeInvalidText        = "22P02"
)

var errAlreadyCancelled = errors.New("déjà annulée")

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Migrate applique les fichiers SQL manquants. Le verrou évite que plusieurs
// instances qui démarrent ensemble les appliquent en double.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			"CREATE TABLE IF NOT EXISTS schema_migration (name TEXT PRIMARY KEY)"); err != nil {
			return err
		}
		for _, name := range names {
			tag, err := tx.Exec(ctx,
				"INSERT INTO schema_migration VALUES ($1) ON CONFLICT DO NOTHING", name)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		return nil
	})
}

func (s *Store) Berths(ctx context.Context, minLength, minDepth int32) ([]booking.Berth, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, length_cm, depth_cm FROM berth
		 WHERE length_cm >= $1 AND depth_cm >= $2 ORDER BY length_cm, id`, minLength, minDepth)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[booking.Berth])
}

func (s *Store) FreeBerths(ctx context.Context, ship booking.Ship, slot booking.Slot) ([]int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT b.id FROM berth b
		 WHERE b.length_cm >= $1 AND b.depth_cm >= $2
		   AND NOT EXISTS (
		       SELECT 1 FROM reservation r
		       WHERE r.berth_id = b.id AND r.status = 'confirmed' AND r.during && $3)
		 ORDER BY b.length_cm, b.depth_cm, b.id`,
		ship.LengthCM, ship.DraftCM, toRange(slot))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Store) Busy(ctx context.Context, berthID int64, window booking.Slot) ([]booking.Slot, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT lower(during), upper(during) FROM reservation
		 WHERE berth_id = $1 AND status = 'confirmed' AND during && $2
		 ORDER BY lower(during)`, berthID, toRange(window))
	if err != nil {
		return nil, err
	}
	busy, err := pgx.CollectRows(rows, pgx.RowToStructByPos[booking.Slot])
	if err != nil || len(busy) > 0 {
		return busy, err
	}
	// Aucune réservation : quai libre ou quai inexistant ?
	var exists bool
	err = s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM berth WHERE id = $1)", berthID).
		Scan(&exists)
	if err == nil && !exists {
		err = booking.ErrNotFound
	}
	return nil, err
}

// Reserve verrouille d'abord la ligne du quai. Les demandes sur un même quai
// passent donc l'une après l'autre, tandis que les autres quais restent
// indépendants. La contrainte d'exclusion reste la garantie finale.
func (s *Store) Reserve(ctx context.Context, req booking.Request) (booking.Event, error) {
	var event booking.Event
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		berth, version, err := lockBerth(ctx, tx, req.BerthID)
		if err != nil {
			return err
		}
		if !berth.Fits(req.Ship) {
			return booking.ErrShipTooLarge
		}
		r, err := scanReservation(tx.QueryRow(ctx,
			`INSERT INTO reservation
			     (client, idempotency_key, berth_id, ship_imo, ship_name, ship_length_cm,
			      ship_draft_cm, during)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT ON CONSTRAINT reservation_idempotency DO NOTHING
			 RETURNING `+columns,
			req.Client, req.IdempotencyKey, req.BerthID, req.Ship.IMO, req.Ship.Name,
			req.Ship.LengthCM, req.Ship.DraftCM, toRange(req.Slot)))
		if errors.Is(err, booking.ErrNotFound) { // rien d'inséré : la clé existe déjà
			return booking.ErrIdempotencyMismatch
		}
		if err != nil {
			return err
		}
		event = booking.Event{Reservation: r, BerthVersion: version}
		return notify(ctx, tx, event)
	})
	if pgCode(err) == codeExclusionViolation {
		err = booking.ErrSlotTaken
	}
	return event, err
}

func (s *Store) Cancel(ctx context.Context, client, id string) (booking.Event, error) {
	current, err := get(ctx, s.pool, client, id)
	if err != nil {
		return booking.Event{}, err
	}
	event := booking.Event{Reservation: current}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Même ordre de verrouillage que Reserve (quai puis réservation) :
		// deux transactions ne peuvent pas s'attendre mutuellement.
		_, version, err := lockBerth(ctx, tx, current.BerthID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			"UPDATE reservation SET status = 'cancelled' WHERE id = $1 AND status = 'confirmed'", id)
		if err != nil {
			return err
		}
		event.Reservation.Status = booking.Cancelled
		if tag.RowsAffected() == 0 {
			return errAlreadyCancelled // annule aussi l'augmentation de version
		}
		event.BerthVersion = version
		return notify(ctx, tx, event)
	})
	if errors.Is(err, errAlreadyCancelled) {
		err = nil // annuler deux fois donne le même résultat
	}
	return event, err
}

func (s *Store) Get(ctx context.Context, client, id string) (booking.Reservation, error) {
	return get(ctx, s.pool, client, id)
}

func (s *Store) Find(ctx context.Context, client, key string) (booking.Reservation, error) {
	return scanReservation(s.pool.QueryRow(ctx,
		"SELECT "+columns+" FROM reservation WHERE client = $1 AND idempotency_key = $2",
		client, key))
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const columns = `id::text, client, berth_id, ship_imo, ship_name, ship_length_cm, ship_draft_cm,
	lower(during), upper(during), status, created_at`

func get(ctx context.Context, q querier, client, id string) (booking.Reservation, error) {
	r, err := scanReservation(q.QueryRow(ctx,
		"SELECT "+columns+" FROM reservation WHERE id = $1::uuid AND client = $2", id, client))
	if pgCode(err) == codeInvalidText {
		err = booking.ErrNotFound
	}
	return r, err
}

func lockBerth(ctx context.Context, tx pgx.Tx, id int64) (booking.Berth, int64, error) {
	var b booking.Berth
	var version int64
	err := tx.QueryRow(ctx,
		`UPDATE berth SET version = version + 1 WHERE id = $1
		 RETURNING id, name, length_cm, depth_cm, version`, id).
		Scan(&b.ID, &b.Name, &b.LengthCM, &b.DepthCM, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = booking.ErrNotFound
	}
	return b, version, err
}

func scanReservation(row pgx.Row) (booking.Reservation, error) {
	var r booking.Reservation
	err := row.Scan(&r.ID, &r.Client, &r.BerthID, &r.Ship.IMO, &r.Ship.Name, &r.Ship.LengthCM,
		&r.Ship.DraftCM, &r.Slot.Start, &r.Slot.End, &r.Status, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = booking.ErrNotFound
	}
	r.Slot.Start, r.Slot.End, r.CreatedAt = r.Slot.Start.UTC(), r.Slot.End.UTC(), r.CreatedAt.UTC()
	return r, err
}

func toRange(s booking.Slot) pgtype.Range[pgtype.Timestamptz] {
	return pgtype.Range[pgtype.Timestamptz]{
		Lower:     pgtype.Timestamptz{Time: s.Start, Valid: true},
		Upper:     pgtype.Timestamptz{Time: s.End, Valid: true},
		LowerType: pgtype.Inclusive, UpperType: pgtype.Exclusive, Valid: true,
	}
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// notify fait partie de la transaction : PostgreSQL n'envoie le message que si
// elle est validée. Pas de réservation sans événement, ni l'inverse.
func notify(ctx context.Context, tx pgx.Tx, event booking.Event) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "SELECT pg_notify($1, $2)", channel, string(payload))
	return err
}
