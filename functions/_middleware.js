// Cloudflare Pages Functions middleware. Static pages and assets are served
// directly by Pages; API, cast, admin, and health paths are proxied to the Go
// backend on the VPS so the public origin stays same-origin for the browser
// and existing CLI clients.
const PROXY_PREFIXES = ['/api/', '/v1/', '/admin/'];
const PROXY_EXACT = new Set(['/healthz']);

function shouldProxy(pathname) {
  if (PROXY_EXACT.has(pathname)) return true;
  return PROXY_PREFIXES.some((prefix) => pathname.startsWith(prefix));
}

function jsonError(status, message) {
  return new Response(JSON.stringify({ error: message }) + '\n', {
    status,
    headers: {
      'Content-Type': 'application/json',
      'Cache-Control': 'no-store',
      'X-Content-Type-Options': 'nosniff',
      'X-Frame-Options': 'DENY',
      'Referrer-Policy': 'no-referrer',
    },
  });
}

function assetRewrite(pathname) {
  if (pathname.startsWith('/tools/') && pathname !== '/tools/') return '/tool/index.html';
  if (pathname.startsWith('/command/')) return '/command/index.html';
  return null;
}

export async function onRequest(context) {
  const url = new URL(context.request.url);
  if (!shouldProxy(url.pathname)) {
    const target = assetRewrite(url.pathname);
    if (target) {
      const assetUrl = new URL(context.request.url);
      assetUrl.pathname = target;
      return context.env.ASSETS.fetch(new Request(assetUrl.toString(), {
        method: context.request.method,
        headers: context.request.headers,
      }));
    }
    return context.next();
  }
  const origin = (context.env.API_ORIGIN || 'https://spell-origin.nirbhay.me').replace(/\/+$/, '');
  const target = new URL(url.pathname + url.search, origin);
  const headers = new Headers(context.request.headers);
  headers.delete('host');
  // Preserve the visitor address for the backend rate limiter when the edge
  // provides it. The backend only trusts these headers from its loopback proxy.
  const clientIP = context.request.headers.get('CF-Connecting-IP');
  if (clientIP) {
    headers.set('X-Forwarded-For', clientIP);
  }
  const method = context.request.method.toUpperCase();
  const init = {
    method,
    headers,
    redirect: 'manual',
  };
  if (method !== 'GET' && method !== 'HEAD') {
    init.body = await context.request.arrayBuffer();
  }
  try {
    return await fetch(target.toString(), init);
  } catch (err) {
    return jsonError(502, 'api origin unavailable');
  }
}
