import test from 'node:test'
import assert from 'node:assert/strict'
import { logSortHeaders, parseLogSort } from '../src/logSort.ts'

test('log headers cycle through both orders and back to the latest calls', () => {
  for (const [key, first, firstAction, secondAction] of [
    ['input_tokens', 'desc', '最多优先', '最少优先'],
    ['output_tokens', 'desc', '最多优先', '最少优先'],
    ['cache_hit_rate', 'asc', '最低优先', '最高优先'],
    ['cached_input_tokens', 'desc', '最多优先', '最少优先'],
    ['uncached_input_tokens', 'desc', '最多优先', '最少优先'],
    ['cache_write_tokens', 'desc', '最多优先', '最少优先'],
    ['cost', 'desc', '最高优先', '最低优先'],
    ['duration', 'desc', '最慢优先', '最快优先'],
    ['first_output', 'desc', '最慢优先', '最快优先'],
    ['output', 'desc', '最慢优先', '最快优先'],
    ['output_tps', 'asc', '最慢优先', '最快优先']
  ]) {
    const second = first === 'asc' ? 'desc' : 'asc'
    let sort = ''
    for (const [next, action] of [[key+'_'+first, firstAction], [key+'_'+second, secondAction], ['', '最新请求优先']]) {
      const headers = logSortHeaders(sort)
      const col = headers.find(c => c.key === key)
      assert.equal(col.next, next)
      assert.equal(col.action, action)
      assert.equal(col.aria, !sort ? undefined : sort.endsWith('_asc') ? 'ascending' : 'descending')
      assert.ok(headers.every(c => c.key === key || !c.aria))
      assert.equal(parseLogSort(next), next)
      sort = next
    }
  }
})

test('cache hits, misses and writes sort independently of hit rate and total input', () => {
  const headers = logSortHeaders('uncached_input_tokens_desc')
  assert.equal(headers.find(c => c.key === 'input_tokens').next, 'input_tokens_desc')
  assert.equal(headers.find(c => c.key === 'cache_hit_rate').next, 'cache_hit_rate_asc')
  assert.equal(headers.find(c => c.key === 'cached_input_tokens').next, 'cached_input_tokens_desc')
  assert.equal(headers.find(c => c.key === 'uncached_input_tokens').next, 'uncached_input_tokens_asc')
  assert.equal(headers.find(c => c.key === 'cache_write_tokens').next, 'cache_write_tokens_desc')
  assert.equal(parseLogSort('cache_write_tokens'), '')
  assert.equal(parseLogSort('cached_input_tokens'), '')
  assert.equal(parseLogSort('uncached_input_tokens'), '')
})

test('output length, elapsed time and speed are distinct sorts', () => {
  const headers = logSortHeaders('output_tokens_desc')
  assert.equal(headers.find(c => c.key === 'input_tokens').next, 'input_tokens_desc')
  assert.equal(headers.find(c => c.key === 'output').next, 'output_desc')
  assert.equal(headers.find(c => c.key === 'output_tps').next, 'output_tps_asc')
  assert.equal(headers.find(c => c.key === 'cost').next, 'cost_desc')
  assert.equal(headers.find(c => c.key === 'cache_hit_rate').next, 'cache_hit_rate_asc')
  for (const sort of [null, 'input_tokens', 'tokens_desc', 'output_tokens_ascending', 'cost', 'held_cost_desc']) {
    assert.equal(parseLogSort(sort), '')
  }
})
