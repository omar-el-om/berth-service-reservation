// Commande loadtest : mesure le débit et la latence, sans rien installer.
//
//	loadtest -mode read       lectures de disponibilités
//	loadtest -mode contention réservations concurrentes sur peu de créneaux
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"os"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	berthv1 "github.com/omar-el-om/berth-service-reservation/gen/berth/v1"
)

type result struct {
	latencies []time.Duration
	codes     map[codes.Code]int
}

func main() {
	addr := flag.String("addr", "localhost:50051", "adresse du service")
	mode := flag.String("mode", "read", "read ou contention")
	workers := flag.Int("workers", 50, "clients simultanés")
	conns := flag.Int("conns", 4, "connexions HTTP/2")
	duration := flag.Duration("duration", 10*time.Second, "durée de la mesure")
	flag.Parse()
	if *mode != "read" && *mode != "contention" || *workers < 1 || *conns < 1 {
		flag.Usage()
		os.Exit(2)
	}

	clients := make([]berthv1.BerthServiceClient, *conns)
	for i := range clients {
		conn, err := grpc.NewClient(*addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		clients[i] = berthv1.NewBerthServiceClient(conn)
	}
	ctx := metadata.AppendToOutgoingContext(context.Background(),
		"authorization", "Bearer "+os.Getenv("BERTH_TOKEN"))

	call := readCall
	if *mode == "contention" {
		call = reserveCall
	}
	for i := range 200 { // chauffe : connexions ouvertes, plans SQL prêts
		_ = readCall(ctx, clients[i%len(clients)])
	}

	results := make([]result, *workers)
	started := time.Now()
	deadline := started.Add(*duration)
	var wg sync.WaitGroup
	for w := range results {
		wg.Go(func() {
			r := result{codes: map[codes.Code]int{}}
			for time.Now().Before(deadline) {
				t := time.Now()
				err := call(ctx, clients[w%len(clients)])
				r.latencies = append(r.latencies, time.Since(t))
				r.codes[status.Code(err)]++
			}
			results[w] = r
		})
	}
	wg.Wait()
	report(results, time.Since(started))
}

func readCall(ctx context.Context, c berthv1.BerthServiceClient) error {
	start := time.Now().Truncate(24*time.Hour).AddDate(0, 0, mrand.IntN(30))
	_, err := c.GetAvailability(ctx, &berthv1.GetAvailabilityRequest{
		BerthId: 1 + mrand.Int64N(10), Window: slot(start, 7*24*time.Hour)})
	return err
}

// Seulement 10 x 24 créneaux possibles : presque toutes les demandes se disputent une place.
func reserveCall(ctx context.Context, c berthv1.BerthServiceClient) error {
	start := time.Now().Truncate(24*time.Hour).AddDate(0, 0, 60).
		Add(time.Duration(mrand.IntN(24)) * time.Hour)
	_, err := c.Reserve(ctx, &berthv1.ReserveRequest{
		IdempotencyKey: rand.Text(), BerthId: 1 + mrand.Int64N(10), Slot: slot(start, time.Hour),
		Ship: &berthv1.Ship{Imo: "9074729", Name: "Charge", LengthCm: 9000, DraftCm: 500}})
	return err
}

func slot(start time.Time, d time.Duration) *berthv1.Slot {
	return &berthv1.Slot{Start: timestamppb.New(start), End: timestamppb.New(start.Add(d))}
}

func report(results []result, elapsed time.Duration) {
	var all []time.Duration
	byCode := map[codes.Code]int{}
	for _, r := range results {
		all = append(all, r.latencies...)
		for c, n := range r.codes {
			byCode[c] += n
		}
	}
	slices.Sort(all)
	percentile := func(p float64) time.Duration {
		return all[max(0, int(math.Ceil(p*float64(len(all))))-1)].Round(10 * time.Microsecond)
	}
	fmt.Printf("appels    %d en %.1f s, soit %.0f par seconde\n",
		len(all), elapsed.Seconds(), float64(len(all))/elapsed.Seconds())
	fmt.Printf("latence   p50 %s   p95 %s   p99 %s\n", percentile(.5), percentile(.95), percentile(.99))
	for c, n := range byCode {
		fmt.Printf("code      %-20s %d\n", c, n)
	}
}
