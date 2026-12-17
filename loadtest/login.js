// login.js - k6 script for login throughput test
// Run: k6 run --vus 10 --duration 30s login.js -e BASE=http://localhost:4353 -e EMAIL=test@example.com -e PASSWORD=password123

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter } from 'k6/metrics';

const BASE = __ENV.BASE || 'http://localhost:4353';
const EMAIL = __ENV.EMAIL || 'test@example.com';
const PASSWORD = __ENV.PASSWORD || 'password123';

const loginFailures = new Counter('login_failures');

export const options = {
  summaryTrendStats: ['avg', 'min', 'med', 'p(50)', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<500'],
    login_failures: ['count<10'],
  },
  scenarios: {
    login: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: '30s', target: 10 },
        { duration: '1m', target: 10 },
        { duration: '30s', target: 0 },
      ],
    },
  },
};

export default function () {
  const jar = http.cookieJar();

  const payload = `mail=${encodeURIComponent(EMAIL)}&password=${encodeURIComponent(PASSWORD)}`;
  const params = {
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    jar: jar,
    redirects: 0,
  };

  const res = http.post(`${BASE}/api/login`, payload, params);

  const cookies = jar.cookiesForURL(`${BASE}/api/login`);
  const ok = check(res, {
    'login status 204': (r) => r.status === 204,
    'has access_token cookie': () => Object.prototype.hasOwnProperty.call(cookies, 'access_token'),
    'has refresh_token cookie': () => Object.prototype.hasOwnProperty.call(cookies, 'refresh_token'),
  });

  if (!ok) {
    loginFailures.add(1);
  }

  sleep(1);
}