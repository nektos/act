const assert = require('node:assert/strict')
const { existsSync, readFileSync } = require('node:fs')
const { join, resolve } = require('node:path')

const root = resolve(__dirname, '../../..')
for (const entry of ['.git', 'untracked.txt', 'action-cache']) {
  assert.equal(existsSync(join(root, entry)), false, entry)
}
assert.equal(readFileSync(join(root, 'tracked.txt'), 'utf8').trim(), 'committed')
assert.equal(readFileSync(join(__dirname, 'pre-state.txt'), 'utf8'), process.env.INPUT_LABEL)
