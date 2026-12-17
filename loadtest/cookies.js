// cookies.js - load a curl Netscape cookie jar into a k6 CookieJar.
//
// k6's CookieJar has no file loader, so parse the jar written by `curl -c`.
// The file is read at the init stage (k6 only allows open() there); call
// loadCookieJar() from setup()/default() so each VU's jar gets the cookies.
const COOKIE_FILE = __ENV.COOKIE_JAR || '';
const RAW = COOKIE_FILE ? open(COOKIE_FILE) : '';

export function loadCookieJar(jar, baseUrl) {
  if (!RAW) {
    throw new Error('COOKIE_JAR env var is required (path to a curl cookie jar)');
  }

  for (let line of RAW.split('\n')) {
    line = line.trim();
    if (line.startsWith('#HttpOnly_')) {
      line = line.slice('#HttpOnly_'.length);
    } else if (line === '' || line.startsWith('#')) {
      continue;
    }

    // domain \t includeSubdomains \t path \t secure \t expires \t name \t value
    const parts = line.split('\t');
    if (parts.length < 7) {
      continue;
    }
    jar.set(baseUrl, parts[5], parts[6], { path: parts[2] || '/' });
  }
}
