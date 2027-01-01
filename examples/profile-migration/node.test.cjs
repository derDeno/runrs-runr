const assert = require('node:assert/strict')
const test = require('node:test')
const fs = require('node:fs')

test('the project selects the Node and Playwright versions', () => {
  assert.equal(process.versions.node, fs.readFileSync('.node-version', 'utf8').trim())
  assert.equal(require('playwright/package.json').version, require('./package.json').devDependencies.playwright)
})

test('temporary build output is writable by the runner', () => {
  assert.notEqual(process.getuid(), 0)
  const dir = fs.mkdtempSync('build-')
  try {
    fs.writeFileSync(dir + '/index.html', '<title>Runner probe</title>')
    assert.match(fs.readFileSync(dir + '/index.html', 'utf8'), /Runner probe/)
  } finally {
    fs.rmSync(dir, { recursive: true })
  }
})
