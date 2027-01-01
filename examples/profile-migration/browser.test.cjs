const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

test('headless Chromium can load and interact with a page', async () => {
  const browser = await chromium.launch()
  try {
    const page = await browser.newPage()
    await page.setContent('<button onclick="this.textContent=42">Compute</button>')
    const button = page.getByRole('button')
    await button.click()
    assert.equal(await button.textContent(), '42')
  } finally {
    await browser.close()
  }
})
