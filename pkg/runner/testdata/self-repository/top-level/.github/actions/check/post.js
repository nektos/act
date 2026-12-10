const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')

assert.equal(readFileSync(join(__dirname, 'pre-state.txt'), 'utf8'), process.env.INPUT_LABEL)
