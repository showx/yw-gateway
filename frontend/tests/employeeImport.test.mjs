import assert from 'node:assert/strict'
import test from 'node:test'
import { exportKeysCSV, parseRoster } from '../src/employeeImport.ts'

test('pasted names preserve order, inner spaces and first spelling across separators',()=>{
  const parsed = parseRoster('\ufeff 张三 、 李四，王五 ; Alex Wu；Chris,\r\n\n alex wu \r李四、赵六、张三',[
    {name:' 张三 ',enabled:false},{name:'CHRIS',team_id:9},
  ])
  assert.deepEqual(parsed,{
    names:['李四','王五','Alex Wu','赵六'],duplicates:['alex wu','李四','张三'],
    existing:['张三','Chris'],invalid:[],
  })
  assert.deepEqual(parseRoster('张三\t李四\t王五',[]).names,['张三','李四','王五'])
  assert.deepEqual(parseRoster(' \r\n，;、\t',[]).names,[])
})

test('select only the named column of a spreadsheet and preserve CSV escaping',()=>{
  assert.deepEqual(parseRoster('\ufeff 姓名\n张三\n李四',[]).names,['张三','李四'])
  const tsv = '工号\t员工姓名\t部门\r\n01\t张三\t研发、设计\n02\t李四\t'
  assert.deepEqual(parseRoster(tsv,[]),{names:['张三','李四'],duplicates:[],existing:[],invalid:[]})
  const csv = '\ufeff"Name","Team","Email"\r\n"Doe, Jane","A","demo@example.org"\r\n"Sam ""Jay"" Wu","B",""'
  assert.deepEqual(parseRoster(csv,[]).names,['Doe, Jane','Sam "Jay" Wu'])
  assert.deepEqual(parseRoster('"部门,岗位";姓名\n"市场,运营";小李',[]).names,['小李'])
})

test('ambiguous and malformed rows require correction before creating keys',()=>{
  for (const text of ['张三\t市场\n李四\t研发','张三,市场\n李四,研发','工号,部门\n1,市场','张三,12345','姓名,姓名\n张三,李四',
    '姓名,分组\n,研发','工号,姓名\n01','"broken,李四','张"三','张三\u0000','张三\u0081','\ufffd','王'.repeat(97)]) {
    const parsed = parseRoster(text,[])
    assert.ok(parsed.invalid.length)
    for (const error of parsed.invalid) assert.match(error,/^第 \d+ 行.+/)
    assert.deepEqual(parsed.names,[])
  }
  assert.deepEqual(parseRoster('𠮷'.repeat(96),[]).names,['𠮷'.repeat(96)])
  const accidental = 'sk-'+'x'.repeat(30)
  const parsed = parseRoster('\n姓名\r\n\r\n张三\n'+accidental+'\n李四\t市场\n王五,研发',[])
  assert.deepEqual(parsed.names,['张三'])
  assert.deepEqual(parsed.invalid.map(error=>error.slice(0,5)),['第 5 行','第 6 行','第 7 行'])
  assert.ok(!JSON.stringify(parsed).includes(accidental))
})

test('CSV preserves each name and key, escaping quotes and guarding formula prefixes',()=>{
  const csv = exportKeysCSV('研发,"一组"',[{name:'张三',key:'example-one'},{name:'Doe, Jane',key:'example-two'}])
  assert.equal(csv,'\ufeff姓名,分组,API Key\r\n"张三","研发,""一组""","example-one"\r\n"Doe, Jane","研发,""一组""","example-two"\r\n')
  assert.deepEqual(parseRoster(csv,[]).names,['张三','Doe, Jane'])
  for (const value of ['=1','+1','-1','@a',' \tA','\ufeff \u200b＋1','　＝5','－9','＠A1']) {
    const row = exportKeysCSV(value,[{name:value,key:'example'}]).split('\r\n')[1]
    assert.equal(row,`"'${value}","'${value}","example"`)
  }
})
