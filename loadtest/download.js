// download.js - k6 script for book file downloads (GET /api/protected/files/...)
// Run: k6 run --vus 10 --duration 60s download.js -e BASE=http://localhost:4353 -e COOKIE_JAR=/path/to/cookies.txt

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter } from 'k6/metrics';
import { loadCookieJar } from './cookies.js';

const BASE = __ENV.BASE || 'http://localhost:4353';
const COOKIE_JAR_PATH = __ENV.COOKIE_JAR;

const dlFailures = new Counter('download_failures');

export const options = {
  summaryTrendStats: ['avg', 'min', 'med', 'p(50)', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<1000'],
    download_failures: ['count<5'],
  },
  scenarios: {
    download: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: '30s', target: 10 },
        { duration: '2m', target: 10 },
        { duration: '30s', target: 0 },
      ],
    },
  },
};

export function setup() {
  if (!COOKIE_JAR_PATH) {
    throw new Error('COOKIE_JAR env var required');
  }
  // First, get the library to discover file URLs
  const jar = http.cookieJar();
  loadCookieJar(jar, BASE);

  const libRes = http.get(`${BASE}/api/protected/library`, { jar });
  if (libRes.status !== 200) {
    throw new Error(`Failed to fetch library: ${libRes.status}`);
  }

  const json = libRes.json();
  const urls = json.files?.map(f => f.url) || [];
  if (urls.length === 0) {
    throw new Error('No books in library to download');
  }

  return { urls };
}

export default function (data) {
  const jar = http.cookieJar();
  loadCookieJar(jar, BASE);

  // Pick a random book URL
  const url = data.urls[Math.floor(Math.random() * data.urls.length)];
  const res = http.get(`${BASE}${url}`, { jar });

  const ok = check(res, {
    'download status 200': (r) => r.status === 200,
    'content-length > 0': (r) => r.headers['Content-Length'] && parseInt(r.headers['Content-Length']) > 0,
    'has nosniff header': (r) => r.headers['X-Content-Type-Options'] === 'nosniff',
    'has CSP sandbox': (r) => r.headers['Content-Security-Policy']?.includes('sandbox'),
  });

  if (!ok) {
    dlFailures.add(1);
  }

  sleep(1);
}