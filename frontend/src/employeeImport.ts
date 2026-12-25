const separators = '\t,，、;；'
const nameHeading = /^(?:姓名|员工姓名|员工名称|name|employee name|full name)$/i
const otherHeading = /^(?:序号|编号|工号|部门|分组|组别|岗位|职位|手机|手机号|电话|邮箱|邮件|密钥|id|team|group|department|email|phone|(?:api )?key)$/i

// Keep separators inside quoted CSV cells. An unfinished or misplaced quote
// must not silently split one employee into multiple recipients.
function cells(line:string, delimiters:string) {
  const fields:string[] = []
  let value = '', quoted = false, closed = false, separator = ''
  for (let i=0; i<line.length; i++) {
    const ch = line[i]
    if (quoted) {
      if (ch!=='"') value+=ch
      else if (line[i+1]==='"') { value+='"'; i++ }
      else { quoted=false; closed=true }
    } else if (delimiters.includes(ch)) {
      separator ||= ch
      fields.push(value.trim())
      value=''
      closed=false
    } else if (ch==='"') {
      if (closed || value.trim()) return
      quoted=true
    } else if (closed && ch.trim()) return
    else value+=ch
  }
  if (!quoted) return {fields:[...fields,value.trim()],separator}
}

function nameError(name:string) {
  if (!name) return '缺少姓名'
  if (/\b(?:sk-|adm_sc_)[\w-]{12,}|\bbearer\s+\S+/i.test(name)) return '疑似包含密钥'
  if (nameHeading.test(name) || otherHeading.test(name)) return '含有表头，请只粘贴姓名列'
  if (/[\p{Cc}\p{Cs}\ufffd]/u.test(name)) return '姓名含有无效字符'
  if ([...name].length>96) return '姓名超过 96 个字符'
}

export function parseRoster(text:string, existing:readonly {name:string}[]) {
  const result:{names:string[],duplicates:string[],existing:string[],invalid:string[]} =
    {names:[],duplicates:[],existing:[],invalid:[]}
  const lines = text.replace(/^\ufeff/,'').split(/\r\n?|\n/)
    .map((line,i)=>({line,at:'第 '+(i+1)+' 行'})).filter(row=>row.line.trim())
  if (!lines.length) return result
  const known = new Set(existing.map(e=>e.name.trim().toLowerCase()))
  const seen = new Set<string>()
  const first = lines[0].line
  const parsed = cells(first,first.includes('\t') ? '\t' : separators)
  const header = parsed?.fields ?? []
  const column = header.findIndex(s=>nameHeading.test(s))
  if (header.filter(s=>nameHeading.test(s)).length>1) {
    result.invalid.push(lines[0].at+'有多个姓名表头，请只保留一列')
    return result
  }
  // A heading fixes both the column and the width, even for one-column sheets.
  const delimiter = column>=0 && parsed?.separator || separators
  if (column>=0) lines.shift()
  // An unlabelled rectangular CSV can easily be a list of name + department.
  const ambiguousCSV = column<0 && parsed?.separator===',' && lines.length>1 &&
    lines.every(({line})=>cells(line,',')?.fields.filter(Boolean).length===header.length)
  for (const {line,at} of lines) {
    const fields = cells(line,delimiter)?.fields
    if (!fields || (column>=0 && fields.length!==header.length)) {
      result.invalid.push(at+'格式有误，请检查引号和列数')
      continue
    }
    const values = column>=0 ? [fields[column]] : fields.filter(Boolean)
    if (values.length>1 && (ambiguousCSV || (lines.length>1 && line.includes('\t')) ||
      values.some(s=>/^\d+$|^\S+@\S+$/.test(s) || otherHeading.test(s)))) {
      result.invalid.push(at+'有多列，请保留姓名表头或只粘贴姓名列')
      continue
    }
    for (const name of values) {
      const error = nameError(name)
      if (error) {
        result.invalid.push(at+error)
        break
      }
      const id = name.toLowerCase()
      if (seen.has(id)) result.duplicates.push(name)
      else {
        seen.add(id)
        if (known.has(id)) result.existing.push(name)
        else result.names.push(name)
      }
    }
  }
  return result
}

// Match the log export's handling of formula prefixes, including fullwidth forms.
function csvCell(value:string) {
  if (/^[\s\p{Cc}\p{Cf}]*[=+@＝＋－＠\t\r\n-]/u.test(value)) value="'"+value
  return '"'+value.replaceAll('"','""')+'"'
}

export function exportKeysCSV(teamName:string, rows:readonly {name:string,key:string}[]) {
  const lines = ['姓名,分组,API Key']
  for (const row of rows) lines.push([row.name,teamName,row.key].map(csvCell).join(','))
  return '\ufeff'+lines.join('\r\n')+'\r\n'
}
