// Test de charge k6 : k6 run -e BERTH_TOKEN=... loadtest/reserve.js
import { check } from "k6";
import exec from "k6/execution";
import grpc from "k6/net/grpc";
import { Counter } from "k6/metrics";

const client = new grpc.Client();
client.load(["../proto"], "berth/v1/berth.proto");

const accepted = new Counter("reservations_acceptees");
const refused = new Counter("reservations_refusees");
const DAY = 24 * 3600 * 1000;

export const options = {
  scenarios: {
    lectures: {
      executor: "ramping-vus",
      exec: "read",
      startVUs: 0,
      stages: [
        { duration: "15s", target: 50 },
        { duration: "45s", target: 50 },
        { duration: "10s", target: 0 },
      ],
    },
    reservations: { executor: "constant-vus", exec: "reserve", vus: 20, duration: "70s" },
  },
  thresholds: {
    checks: ["rate>0.999"],
    "grpc_req_duration{scenario:lectures}": ["p(95)<50"],
    "grpc_req_duration{scenario:reservations}": ["p(95)<200"],
  },
};

const params = { metadata: { authorization: `Bearer ${__ENV.BERTH_TOKEN}` } };

function connect() {
  // Une connexion par utilisateur virtuel, gardée pendant tout le test.
  if (__ITER === 0) client.connect(__ENV.BERTH_ADDR || "localhost:50051", { plaintext: true });
}

function slot(start, hours) {
  return {
    start: new Date(start).toISOString(),
    end: new Date(start + hours * 3600 * 1000).toISOString(),
  };
}

const pick = (n) => Math.floor(Math.random() * n);
const today = () => Math.floor(Date.now() / DAY) * DAY;

export function read() {
  connect();
  const response = client.invoke(
    "berth.v1.BerthService/GetAvailability",
    { berth_id: 1 + pick(10), window: slot(today() + pick(30) * DAY, 7 * 24) },
    params,
  );
  check(response, { "lecture réussie": (r) => r.status === grpc.StatusOK });
}

export function reserve() {
  connect();
  const response = client.invoke(
    "berth.v1.BerthService/Reserve",
    {
      idempotency_key: `k6-${Date.now()}-${exec.vu.idInTest}-${__ITER}`,
      berth_id: 1 + pick(10),
      ship: { imo: "9074729", name: "Charge k6", length_cm: 9000, draft_cm: 500 },
      slot: slot(today() + 60 * DAY + pick(24) * 3600 * 1000, 1),
    },
    params,
  );
  // Un refus « créneau déjà pris » est une réponse correcte.
  check(response, {
    "réponse attendue": (r) => r.status === grpc.StatusOK || r.status === grpc.StatusFailedPrecondition,
  });
  (response.status === grpc.StatusOK ? accepted : refused).add(1);
}
