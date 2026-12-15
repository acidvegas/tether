const test = require('node:test'); const assert = require('node:assert');
const { handsfreeOK } = require('../../cmd/tether/assets/web/car-core.js');
test('android chromium only', () => {
  const vanadium = 'Mozilla/5.0 (Linux; Android 17) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Mobile Safari/537.36';
  assert.equal(handsfreeOK(vanadium, true, true), true);
  assert.equal(handsfreeOK(vanadium, false, true), false);
  assert.equal(handsfreeOK(vanadium, true, false), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 Version/19.0 Mobile/15E148 Safari/604.1', true, true), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36', true, true), false);
  assert.equal(handsfreeOK('Mozilla/5.0 (Android 17; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0', true, true), false);
});
