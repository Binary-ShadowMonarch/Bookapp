// ratelimit.js - k6 script for rate limit testing (nginx auth routes)
// Run: k6 run ratelimit.js -e BASE=http://localhost:4353

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter } from 'k6/metrics';

const BASE = __ENV.BASE || 'http://localhost:4353';

const rateLimited = new Counter('rate_limited_requests');
const totalRequests = new Counter('total_requests');

export const options = {
  summaryTrendStats: ['avg', 'min', 'med', 'p(50)', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    rate_limited_requests: ['count>0'], // expect some 429s
  },
  scenarios: {
    register_verify: {
      executor: 'per-vu-iterations',
      vus: 1,
      iterations: 15,
      maxDuration: '30s',
    },
    signup_verify: {
      executor: 'per-vu-iterations',
      vus: 1,
      iterations: 15,
      startTime: '5s',
      maxDuration: '30s',
    },
    signup_get: {
      executor: 'per-vu-iterations',
      vus: 1,
      iterations: 20,
      startTime: '10s',
      maxDuration: '30s',
    },
  },
};

export default function () {
  totalRequests.add(1);

  // Test 1: POST /api/register/verify (rate limited to ~4/min)
  let res = http.post(`${BASE}/api/register/verify`, 'mail=test@example.com&code=000000', {
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
  });
  check(res, { 'register/verify 401 or 429': (r) => r.status === 401 || r.status === 429 });
  if (res.status === 429) rateLimited.add(1);
  sleep(2);

  // Test 2: POST /signup/verify (via frontend, rate limited to ~4/min)
  res = http.post(`${BASE}/signup/verify`, 'mail=test@example.com&code=000000', {
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
  });
  check(res, { 'signup/verify 401 or 429': (r) => r.status === 401 || r.status === 429 });
  if (res.status === 429) rateLimited.add(1);
  sleep(2);

  // Test 3: GET /signup (should NOT be rate limited)
  res = http.get(`${BASE}/signup`);
  check(res, { 'GET /signup 200': (r) => r.status === 200 });
  sleep(0.1);
}