// Mở trang giả ở https://example.test (nằm trong WEB_ORIGINS) rồi chạy page.mjs.
const fs = require('node:fs');
const path = require('node:path');
const req = require('node:module').createRequire(path.join(process.env.FIREBASE_NODE_MODULES, '..', 'x.js'));
const { chromium } = req('playwright');

(async () => {
  const bundle = process.argv[2];
  // Trang "public" gọi vào localhost bị Chromium chặn; máy thật dùng tên miền thật nên không vướng.
  const browser = await chromium.launch({
    args: ['--disable-features=LocalNetworkAccessChecks,PrivateNetworkAccessRespectPreflightResults,BlockInsecurePrivateNetworkRequests'],
  });
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await context.newPage();
  page.on('console', (m) => console.log('console:', m.text().slice(0, 300)));
  await page.route('https://example.test/**', (r) => r.request().url().endsWith('/b.js')
    ? r.fulfill({ contentType: 'text/javascript', body: fs.readFileSync(bundle) })
    : r.fulfill({ contentType: 'text/html', body: '<!doctype html><script src="/b.js"></script>' }));
  await page.goto('https://example.test/');
  console.log('trình duyệt:', await page.evaluate(() => window.smoke()));
  await browser.close();
})().catch((e) => { console.error(e); process.exit(1); });
