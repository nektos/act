const { writeFileSync } = require('node:fs')
const { join } = require('node:path')

writeFileSync(join(__dirname, 'pre-state.txt'), process.env.INPUT_LABEL)
