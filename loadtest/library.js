// library.js - k6 script for library listing (GET /api/protected/library)
// Run: k6 run --vus 20 --duration 60s library.js -e BASE=http://localhost:4353 -e COOKIE_JAR=/path/to/cookies.txt

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter } from 'k6/metrics';
import { loadCookieJar } from './cookies.js';

const BASE = __ENV.BASE || 'http://localhost:4353';
const COOKIE_JAR_PATH = __ENV.COOKIE_JAR;

const libFailures = new Counter('library_failures');

export const options = {
  summaryTrendStats: ['avg', 'min', 'med', 'p(50)', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<200'],
    library_failures: ['count<5'],
  },
  scenarios: {
    library: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: '30s', target: 20 },
        { duration: '2m', target: 20 },
        { duration: '30s', target: 0 },
      ],
    },
  },
};

export function setup() {
  if (!COOKIE_JAR_PATH) {
    throw new Error('COOKIE_JAR env var required (path to cookies.txt from seed.sh)');
  }
  return {};
}

export default function () {
  const jar = http.cookieJar();
  loadCookieJar(jar, BASE);

  const res = http.get(`${BASE}/api/protected/library`, { jar });

  const ok = check(res, {
    'library status 200': (r) => r.status === 200,
    'has files array': (r) => {
      try {
        const json = r.json();
        return Array.isArray(json.files);
      } catch {
        return false;
      }
    },
  });

  if (!ok) {
    libFailures.add(1);
  }

  sleep(0.5);
}