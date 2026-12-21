import assert from 'node:assert/strict'
import test from 'node:test'
import { fileSize, modelError, questions, searchQuestions, tools } from '../src/guide.ts'

test('guide search covers questions, answers, case and error codes', () => {
  assert.equal(searchQuestions(' ').length, questions.length)
  assert.deepEqual(searchQuestions('  429  限流 ').map(item => item.link), ['usage'])
  assert.equal(searchQuestions('x-request-id').length, 1)
  assert.match(searchQuestions('clash 更新')[0].a, /内网地址保持直连/)
  assert.equal(searchQuestions('UNMATCHED-SEARCH').length, 0)
  for (const code of ['401','403','404','429','502','503']) assert.ok(searchQuestions(code).length)
})

test('the model input flags keys and whitespace before generating a template', () => {
  for (const alias of ['', 'team/model', 'abc-1.2']) assert.equal(modelError(alias), '')
  for (const value of ['sk-yw-example', 'Bearer example', 'multi word', 'one\ntwo']) assert.ok(modelError(value))
})

test('separate tool files are unique and sizes come from the actual manifest', () => {
  assert.equal(new Set(tools.map(item => item.file)).size, 4)
  assert.ok(tools.find(item => item.file === 'Clash-Verge-2.6.0.exe')?.optional)
  assert.ok(tools.every(item => !item.file.endsWith('.zip')))
  assert.equal(fileSize(60556305), '57.8 MB')
  assert.equal(fileSize(813088), '794 KB')
  assert.equal(fileSize(23248896), '22.2 MB')
})
