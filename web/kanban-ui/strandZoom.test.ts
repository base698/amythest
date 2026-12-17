import assert from 'node:assert/strict'
import test from 'node:test'
import { graphColumns, graphScale, gestureZoom, zoomScroll } from './strandZoom.ts'

test('Fit uses the entire viewport even for large linked graphs', () => {
  assert.equal(graphScale(0, { width: 600, height: 400 }, { right: 2400, bottom: 1600 }), .25)
  assert.equal(graphScale(0, { width: 600, height: 400 }, { right: 200, bottom: 100 }), 1)
  assert.equal(graphScale(0, { width: 0, height: 0 }, { right: 200, bottom: 100 }), 1)
})

test('presets have distinct scales and never change graph columns', () => {
  const graph = { right: 2400, bottom: 1600 }
  assert.deepEqual([50, 75, 100, 125, 150].map(zoom => graphScale(zoom, { width: 600, height: 400 }, graph)),
    [.5, .75, 1, 1.25, 1.5])
  assert.equal(graphColumns(600), 2)
  assert.equal(graphColumns(900), 3)
})

test('wheel and pinch start from actual Fit scale and bound extreme gestures', () => {
  assert.equal(gestureZoom(0, .25, 1.2), 30)
  assert.equal(gestureZoom(100, .25, .8), 80)
  assert.equal(gestureZoom(0, .25, 1000), 400)
  assert.equal(gestureZoom(0, .25, .001), 5)
  assert.equal(gestureZoom(0, .02, .8), 0, 'zooming out must not enlarge a graph fitted below 5%')
  const tinyStep = gestureZoom(0, .0025, Math.exp(.01))
  assert.ok(tinyStep > .25, 'one small wheel step must change a tiny Fit scale')
  assert.ok(gestureZoom(tinyStep, .0025, Math.exp(.01)) > tinyStep)
})

test('zoom keeps the same content coordinate beneath the gesture', () => {
  assert.deepEqual(zoomScroll({ x: 120, y: 80 }, { x: 90, y: 40 }, .5, 1), { x: 330, y: 200 })
  assert.deepEqual(zoomScroll({ x: 0, y: 0 }, { x: 450, y: 250 }, 1, 2,
    { x: 100, y: 100 }, { x: 0, y: 0 }), { x: 250, y: 50 },
    'a centered plot must retain the point under the cursor')
})
