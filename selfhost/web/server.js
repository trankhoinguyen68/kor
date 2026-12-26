'use strict';
// Phục vụ web tĩnh theo đúng phần "hosting" trong firebase.json của dự án
// (headers, rewrites, redirects, cleanUrls...), thay cho Firebase Hosting.
// Rewrite tới function được chuyển sang service api.
//
//   WEB_DOMAINS="example.com, www.example.com"   thư mục /site   (firebase.json + public)
//   WEB2_DOMAINS="app.example.com"               thư mục /site2  (không bắt buộc)

const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { default: superstatic } = require('superstatic');

const list = (s) => (s || '').split(',').map((x) => x.trim().toLowerCase()).filter(Boolean);

function hosting(dir, site) {
  const all = JSON.parse(fs.readFileSync(path.join(dir, 'firebase.json'), 'utf8')).hosting;
  const config = !Array.isArray(all) ? all
    : site ? all.find((h) => h.site === site || h.target === site) : all[0];
  if (!config) throw new Error(`${dir}/firebase.json không có phần hosting${site ? ` cho "${site}"` : ''}`);
  return { ...config, public: 'public' };
}

// "bytes=a-b", "bytes=a-", "bytes=-n". Kiểu khác thì trả cả file, như chuẩn cho phép.
function parseRange(header, size) {
  const m = /^bytes=(\d*)-(\d*)$/.exec(header || '');
  if (!m || (!m[1] && !m[2]) || !size) return null;
  const start = m[1] ? Number(m[1]) : Math.max(0, size - Number(m[2]));
  const end = m[1] && m[2] ? Math.min(Number(m[2]), size - 1) : size - 1;
  return start <= end ? { start, end, size } : null;
}

// Hai việc superstatic không làm: trả từng đoạn file (Safari cần để phát video)
// và trả 304 khi trình duyệt đã có đúng bản đó.
function withCaching(files) {
  return async (req, name) => {
    const f = await files(req, name);
    if (!f) return f;
    const { res } = req;
    const etag = `"${f.etag}"`;
    const known = (req.headers['if-none-match'] || '').split(',').some((x) => x.trim().replace(/^W\//, '') === etag);
    const ifRange = req.headers['if-range'];
    const r = !known && req.method === 'GET' && (!ifRange || ifRange === etag) && parseRange(req.headers.range, f.size);
    if (r) delete req.headers['accept-encoding']; // nén rồi thì số byte không còn đúng
    res.setHeader('Accept-Ranges', 'bytes');
    const writeHead = res.writeHead.bind(res) // headers của firebase.json gắn ở đây;
    res.writeHead = (code, ...rest) => {
      if (code === 200 && known) {
        code = 304;
        for (const h of ['Content-Length', 'Content-Type', 'Content-Encoding', 'Transfer-Encoding']) res.removeHeader(h);
      } else if (code === 200 && r) {
        code = 206;
        res.setHeader('Content-Range', `bytes ${r.start}-${r.end}/${r.size}`);
      }
      return writeHead(code, ...rest);
    };
    if (!r) return { ...f, etag };
    f.stream.destroy();
    return { ...f, etag, size: r.end - r.start + 1, stream: fs.createReadStream(f.stream.path, { start: r.start, end: r.end }) };
  };
}

function toFunction(api, name) {
  return (req, res, next) => {
    const out = http.request(new URL(`/${name}${req.url}`, api), {
      method: req.method, headers: { ...req.headers, 'x-forwarded-host': req.headers.host },
    }, (r) => {
      res.writeHead(r.statusCode, r.headers);
      r.pipe(res);
      r.on('error', () => res.destroy());
    });
    out.on('error', (e) => (res.headersSent ? res.destroy() : next(e)));
    res.on('close', () => out.destroy());
    req.pipe(out);
  };
}

function site(dir, { api, name } = {}) {
  const config = hosting(dir, name);
  const files = require('superstatic/lib/providers/fs')({ cwd: dir, public: 'public' });
  return superstatic({
    cwd: dir, config, stack: 'strict', compression: true, fallthrough: false, provider: withCaching(files),
    rewriters: {
      function: async (rewrite) => {
        const f = rewrite.function;
        return toFunction(api, typeof f === 'string' ? f : f.functionId);
      },
    },
  });
}

/** @param {{domains: string[], dir: string, name?: string}[]} sites */
function createServer(sites, { api = 'http://api:8080' } = {}) {
  const served = sites.map((s) => ({ ...s, handle: site(s.dir, { api, name: s.name }) }));
  return http.createServer((req, res) => {
    if (req.url === '/__health') return res.end('ok');
    const fail = (code, text) => {
      if (res.headersSent) return res.destroy();
      return res.writeHead(code, { 'content-type': 'text/plain; charset=utf-8' }).end(text);
    };
    const host = (req.headers.host || '').replace(/:\d+$/, '').toLowerCase();
    const s = served.find((x) => x.domains.includes(host));
    if (!s) return fail(421, 'Tên miền này chưa khai báo trong WEB_DOMAINS');
    let parts;
    try {
      parts = decodeURIComponent(req.url.split('?')[0]).split('/');
    } catch {
      return fail(400, 'Đường dẫn sai');
    }
    // Firebase không tải các file này lên ("ignore" mặc định).
    if (parts.some((p) => p === 'node_modules' || (p.startsWith('.') && p !== '.well-known'))) return fail(404, 'Not found');
    // Có If-None-Match thì If-Modified-Since phải bị bỏ qua: nếu không, đưa bản
    // cũ hơn lên lại sẽ bị trả lời "không đổi".
    if (req.headers['if-none-match']) delete req.headers['if-modified-since'];
    req.res = res; // cho withCaching
    // File không có thì đừng để trình duyệt nhớ: ngay sau khi đưa bản mới lên,
    // "không có" là chuyện tạm thời, mà /assets thường được khai nhớ cả năm.
    const writeHead = res.writeHead.bind(res);
    res.writeHead = (code, ...rest) => {
      if (code === 404) res.setHeader('Cache-Control', 'no-store');
      return writeHead(code, ...rest);
    };
    return s.handle(req, res, (e) => {
      if (e) console.error(e);
      fail(e ? 502 : 404, e ? 'Lỗi server' : 'Not found');
    });
  });
}

function main() {
  const { WEB_DOMAINS, WEB2_DOMAINS, WEB_SITE, WEB2_SITE, API_URL, PORT } = process.env;
  const sites = [{ domains: list(WEB_DOMAINS), dir: '/site', name: WEB_SITE }];
  if (list(WEB2_DOMAINS).length) sites.push({ domains: list(WEB2_DOMAINS), dir: '/site2', name: WEB2_SITE });
  const server = createServer(sites, { api: API_URL });
  server.keepAliveTimeout = 620_000; // lâu hơn Caddy, xem https-host/server.js
  server.listen(Number(PORT || 8080), () => console.log(`Web: ${sites.map((s) => s.domains.join(', ')).join(' | ')}`));
  for (const sig of ['SIGTERM', 'SIGINT']) {
    process.on(sig, () => { server.close(() => process.exit(0)); setTimeout(() => process.exit(0), 5000).unref(); });
  }
}

if (require.main === module) main();
module.exports = { createServer, parseRange };
