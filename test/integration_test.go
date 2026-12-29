// Package test vérifie le service complet avec de vrais PostgreSQL et Redis.
package test

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	berthv1 "github.com/omar-el-om/berth-service-reservation/gen/berth/v1"
	"github.com/omar-el-om/berth-service-reservation/internal/booking"
	"github.com/omar-el-om/berth-service-reservation/internal/grpcapi"
	"github.com/omar-el-om/berth-service-reservation/internal/postgres"
	"github.com/omar-el-om/berth-service-reservation/internal/redisx"
	"github.com/omar-el-om/berth-service-reservation/internal/telemetry"
)

const (
	agentToken = "jeton-de-test-agent"
	otherToken = "jeton-de-test-autre"
)

type env struct {
	client berthv1.BerthServiceClient
	pool   *pgxpool.Pool
	redis  *redis.Client
}

func setup(t *testing.T, limitPerSecond, burst int) *env {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL absent")
	}
	ctx, cancel := context.WithCancel(context.Background())
	pool, err := pgxpool.New(ctx, url)
	check(t, err)
	check(t, postgres.Migrate(ctx, pool))
	_, err = pool.Exec(ctx, "TRUNCATE reservation; UPDATE berth SET version = 0")
	check(t, err)

	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: 14})
	check(t, rdb.FlushDB(ctx).Err())

	log := slog.New(slog.DiscardHandler)
	metrics := telemetry.New()
	service := booking.NewService(postgres.NewStore(pool), redisx.NewCache(rdb, log, metrics.CacheRead), log)
	hub := grpcapi.NewHub()
	listening := make(chan struct{})
	go func() {
		defer close(listening)
		postgres.Listen(ctx, url, log, func(ctx context.Context, e booking.Event) {
			service.OnEvent(ctx, e)
			hub.Publish(e)
		}, hub.DisconnectAll)
	}()

	guard := &grpcapi.Guard{Metrics: metrics, Log: log,
		Tokens:  map[string]string{agentToken: "agent", otherToken: "autre"},
		Limiter: redisx.NewLimiter(rdb, limitPerSecond, burst)}
	server := grpc.NewServer(grpc.UnaryInterceptor(guard.Unary), grpc.StreamInterceptor(guard.Stream))
	berthv1.RegisterBerthServiceServer(server, grpcapi.NewServer(service, hub, metrics, log))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient(listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	check(t, err)

	t.Cleanup(func() {
		_ = conn.Close()
		server.Stop()
		cancel()
		<-listening
		_ = rdb.Close()
		pool.Close()
	})
	return &env{client: berthv1.NewBerthServiceClient(conn), pool: pool, redis: rdb}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("code %s attendu, obtenu %s (%v)", want, got, err)
	}
}

func as(token string) context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+token)
}

var base = time.Now().Add(48 * time.Hour).Truncate(time.Hour)

func hours(from, to int) *berthv1.Slot {
	return &berthv1.Slot{Start: timestamppb.New(base.Add(time.Duration(from) * time.Hour)),
		End: timestamppb.New(base.Add(time.Duration(to) * time.Hour))}
}

func reserve(key string, berth int64, slot *berthv1.Slot) *berthv1.ReserveRequest {
	return &berthv1.ReserveRequest{IdempotencyKey: "cle-" + key + "-000", BerthId: berth, Slot: slot,
		Ship: &berthv1.Ship{Imo: "9074729", Name: "Navire", LengthCm: 11000, DraftCm: 600}}
}

// Le test central : 200 demandes simultanées pour le même créneau.
func TestUneSeuleReservationSous200DemandesSimultanees(t *testing.T) {
	e := setup(t, 0, 0)
	var ok, refused atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 200 {
		wg.Go(func() {
			<-start
			_, err := e.client.Reserve(as(agentToken), reserve(fmt.Sprint(i), 1, hours(0, 8)))
			switch status.Code(err) {
			case codes.OK:
				ok.Add(1)
			case codes.FailedPrecondition:
				refused.Add(1)
			default:
				t.Errorf("erreur inattendue : %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if ok.Load() != 1 || refused.Load() != 199 {
		t.Fatalf("%d acceptées, %d refusées", ok.Load(), refused.Load())
	}
}

// Réservations et annulations au hasard, puis vérification dans la base.
func TestAucunChevauchementApresActiviteAleatoire(t *testing.T) {
	e := setup(t, 0, 0)
	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(worker), 7))
			for i := range 40 {
				from := rng.IntN(100)
				berth := int64(rng.IntN(4)) // 0 : quai choisi par le service
				r, err := e.client.Reserve(as(agentToken),
					reserve(fmt.Sprintf("%d-%d", worker, i), berth, hours(from, from+1+rng.IntN(10))))
				if c := status.Code(err); c != codes.OK && c != codes.FailedPrecondition {
					t.Errorf("erreur inattendue : %v", err)
				}
				if err == nil && rng.IntN(3) == 0 {
					if _, err := e.client.CancelReservation(as(agentToken),
						&berthv1.CancelReservationRequest{Id: r.GetId()}); err != nil {
						t.Errorf("annulation : %v", err)
					}
				}
			}
		})
	}
	wg.Wait()

	var confirmed, overlaps int
	check(t, e.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM reservation WHERE status = 'confirmed'").Scan(&confirmed))
	check(t, e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM reservation a JOIN reservation b
		 ON a.berth_id = b.berth_id AND a.id < b.id AND a.during && b.during
		 WHERE a.status = 'confirmed' AND b.status = 'confirmed'`).Scan(&overlaps))
	if confirmed == 0 || overlaps != 0 {
		t.Fatalf("%d réservations, %d chevauchements", confirmed, overlaps)
	}
	// Le cache doit dire la même chose que la base.
	for berth := int64(1); berth <= 10; berth++ {
		resp, err := e.client.GetAvailability(as(agentToken),
			&berthv1.GetAvailabilityRequest{BerthId: berth, Window: hours(0, 120)})
		check(t, err)
		free := time.Duration(0)
		for _, s := range resp.GetFree() {
			free += s.GetEnd().AsTime().Sub(s.GetStart().AsTime())
		}
		var busySeconds int64
		check(t, e.pool.QueryRow(context.Background(),
			`SELECT coalesce(sum(extract(epoch FROM upper(during) - lower(during))), 0)::bigint
			 FROM reservation WHERE berth_id = $1 AND status = 'confirmed'`, berth).Scan(&busySeconds))
		if free+time.Duration(busySeconds)*time.Second != 120*time.Hour {
			t.Errorf("quai %d : libre %v, occupé %d s", berth, free, busySeconds)
		}
	}
}

func TestMemeCleEnParallele(t *testing.T) {
	e := setup(t, 0, 0)
	ids := make([]string, 30)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			r, err := e.client.Reserve(as(agentToken), reserve("identique", 0, hours(0, 5)))
			if err != nil {
				t.Errorf("demande répétée refusée : %v", err)
				return
			}
			ids[i] = r.GetId()
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("plusieurs réservations pour une seule clé : %v", ids)
		}
	}
	_, err := e.client.Reserve(as(agentToken), reserve("identique", 0, hours(50, 55)))
	wantCode(t, err, codes.AlreadyExists)
}

func TestCreneauxVoisinsAcceptes(t *testing.T) {
	e := setup(t, 0, 0)
	for i, s := range []*berthv1.Slot{hours(0, 4), hours(4, 8)} {
		_, err := e.client.Reserve(as(agentToken), reserve(fmt.Sprint("v", i), 2, s))
		check(t, err)
	}
	_, err := e.client.Reserve(as(agentToken), reserve("milieu", 2, hours(3, 5)))
	wantCode(t, err, codes.FailedPrecondition)
}

func TestCacheAJourApresReservationEtAnnulation(t *testing.T) {
	e := setup(t, 0, 0)
	count := func() int {
		resp, err := e.client.GetAvailability(as(agentToken),
			&berthv1.GetAvailabilityRequest{BerthId: 3, Window: hours(0, 24)})
		check(t, err)
		return len(resp.GetFree())
	}
	if count() != 1 || count() != 1 { // la deuxième lecture vient du cache
		t.Fatal("quai libre attendu")
	}
	r, err := e.client.Reserve(as(agentToken), reserve("cache", 3, hours(8, 12)))
	check(t, err)
	if n := count(); n != 2 {
		t.Fatalf("2 créneaux attendus après réservation, obtenu %d", n)
	}
	cancel := &berthv1.CancelReservationRequest{Id: r.GetId()}
	for range 2 { // annuler deux fois donne la même réponse
		r, err = e.client.CancelReservation(as(agentToken), cancel)
		check(t, err)
		if r.GetStatus() != berthv1.Status_STATUS_CANCELLED {
			t.Fatalf("statut %v", r.GetStatus())
		}
	}
	if n := count(); n != 1 {
		t.Fatalf("1 créneau attendu après annulation, obtenu %d", n)
	}
}

func TestRedisEnPanne(t *testing.T) {
	e := setup(t, 100, 100)
	check(t, e.redis.Close())
	_, err := e.client.Reserve(as(agentToken), reserve("sans-redis", 4, hours(0, 4)))
	check(t, err)
	resp, err := e.client.GetAvailability(as(agentToken),
		&berthv1.GetAvailabilityRequest{BerthId: 4, Window: hours(0, 24)})
	check(t, err)
	if len(resp.GetFree()) != 1 {
		t.Fatalf("créneaux : %v", resp.GetFree())
	}
}

func TestSuiviEnDirect(t *testing.T) {
	e := setup(t, 0, 0)
	ctx, cancel := context.WithTimeout(as(agentToken), 10*time.Second)
	defer cancel()
	stream, err := e.client.WatchReservations(ctx, &berthv1.WatchReservationsRequest{BerthId: 5})
	check(t, err)
	_, err = stream.Header() // l'abonnement est actif
	check(t, err)
	time.Sleep(200 * time.Millisecond) // laisse la commande LISTEN s'installer

	_, err = e.client.Reserve(as(agentToken), reserve("autre-quai", 6, hours(0, 4)))
	check(t, err)
	r, err := e.client.Reserve(as(agentToken), reserve("suivi", 5, hours(0, 4)))
	check(t, err)
	_, err = e.client.CancelReservation(as(agentToken), &berthv1.CancelReservationRequest{Id: r.GetId()})
	check(t, err)
	for i, want := range []berthv1.Status{berthv1.Status_STATUS_CONFIRMED, berthv1.Status_STATUS_CANCELLED} {
		event, err := stream.Recv()
		check(t, err)
		if event.GetReservation().GetId() != r.GetId() || event.GetReservation().GetStatus() != want ||
			event.GetBerthVersion() != int64(i+1) {
			t.Fatalf("événement %d inattendu : %v", i, event)
		}
	}
}

func TestQuaiLeMieuxAdapte(t *testing.T) {
	e := setup(t, 0, 0)
	req := reserve("grand", 0, hours(0, 4))
	req.Ship.LengthCm, req.Ship.DraftCm = 29000, 1300
	r, err := e.client.Reserve(as(agentToken), req)
	check(t, err)
	if r.GetBerthId() != 7 { // Quai Sud 1 : 300 m, 14 m
		t.Fatalf("quai %d", r.GetBerthId())
	}
	req = reserve("trop-grand", 1, hours(0, 4))
	req.Ship.LengthCm = 39000
	_, err = e.client.Reserve(as(agentToken), req)
	wantCode(t, err, codes.InvalidArgument)
}

func TestAcces(t *testing.T) {
	e := setup(t, 0, 0)
	_, err := e.client.ListBerths(context.Background(), &berthv1.ListBerthsRequest{})
	wantCode(t, err, codes.Unauthenticated)
	_, err = e.client.ListBerths(as("mauvais-jeton"), &berthv1.ListBerthsRequest{})
	wantCode(t, err, codes.Unauthenticated)

	r, err := e.client.Reserve(as(agentToken), reserve("privee", 1, hours(0, 4)))
	check(t, err)
	// Un autre client ne peut ni lire, ni annuler, ni deviner que la réservation existe.
	_, err = e.client.GetReservation(as(otherToken), &berthv1.GetReservationRequest{Id: r.GetId()})
	wantCode(t, err, codes.NotFound)
	_, err = e.client.CancelReservation(as(otherToken), &berthv1.CancelReservationRequest{Id: r.GetId()})
	wantCode(t, err, codes.NotFound)
	_, err = e.client.GetReservation(as(agentToken), &berthv1.GetReservationRequest{Id: "pas-un-uuid"})
	wantCode(t, err, codes.NotFound)
	_, err = e.client.GetAvailability(as(agentToken),
		&berthv1.GetAvailabilityRequest{BerthId: 999, Window: hours(0, 4)})
	wantCode(t, err, codes.NotFound)
	_, err = e.client.GetAvailability(as(agentToken), &berthv1.GetAvailabilityRequest{BerthId: 1})
	wantCode(t, err, codes.InvalidArgument)
}

func TestLimiteDeDebit(t *testing.T) {
	e := setup(t, 5, 10)
	refused := 0
	for range 30 {
		_, err := e.client.ListBerths(as(agentToken), &berthv1.ListBerthsRequest{})
		if status.Code(err) == codes.ResourceExhausted {
			refused++
		}
	}
	if refused < 15 || refused > 20 {
		t.Fatalf("%d refus sur 30, environ 20 attendus", refused)
	}
	_, err := e.client.ListBerths(as(otherToken), &berthv1.ListBerthsRequest{})
	check(t, err) // chaque client a son propre seau
	time.Sleep(500 * time.Millisecond)
	_, err = e.client.ListBerths(as(agentToken), &berthv1.ListBerthsRequest{})
	check(t, err) // des jetons sont revenus
}
