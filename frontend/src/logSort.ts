const byCount = { ascFirst:false, firstAction:'最多优先', secondAction:'最少优先' }
const byTime = { ascFirst:false, firstAction:'最慢优先', secondAction:'最快优先' }
const columns = [
  { key:'input_tokens', label:'输入 Token', hint:'输入总量，包含缓存读取和写入', ...byCount },
  { key:'output_tokens', label:'输出 Token', hint:'本次请求的输出 Token 数', ...byCount },
  { key:'cache_hit_rate', label:'缓存命中率', hint:'缓存读取 Token 占总输入的比例，缓存写入不算命中',
    ascFirst:true, firstAction:'最低优先', secondAction:'最高优先' },
  { key:'cached_input_tokens', label:'命中输入 Token', hint:'从缓存读取的输入 Token 数，不含本次写入', ...byCount },
  { key:'uncached_input_tokens', label:'未命中输入 Token', hint:'总输入减去缓存读取，包含本次写入缓存的 Token', ...byCount },
  { key:'cache_write_tokens', label:'缓存写入 Token', hint:'本次新写入缓存的输入 Token 数，已包含在未命中输入中', ...byCount },
  { key:'duration', label:'总耗时', hint:'从额度预留开始计时', ...byTime },
  { key:'first_output', label:'首次输出', hint:'从接收请求到网关首次观察到模型内容或工具调用', ...byTime },
  { key:'output', label:'后续耗时', hint:'从首次输出到转发结束，包含输出间隔和收尾等待', ...byTime },
  { key:'output_tps', label:'输出速度', hint:'已确认的输出 Token 数除以后续耗时，包含输出间隔和收尾等待',
    ...byTime, ascFirst:true },
  { key:'cost', label:'费用', hint:'按员工结算金额排序，不含超额未扣部分，预留中的请求排在最后',
    ascFirst:false, firstAction:'最高优先', secondAction:'最低优先' }
]

export function parseLogSort(value:string | null) {
  return value && columns.some(c => value===c.key+'_desc' || value===c.key+'_asc') ? value : ''
}

export function logSortHeaders(sort:string) {
  return columns.map(column => {
    const {ascFirst, firstAction, secondAction} = column
    const first = column.key + (ascFirst ? '_asc' : '_desc')
    const second = column.key + (ascFirst ? '_desc' : '_asc')
    const selected = sort===first || sort===second
    const next = !selected ? first : sort===first ? second : ''
    const action = !selected ? firstAction : sort===first ? secondAction : '最新请求优先'
    const aria = !selected ? undefined : sort.endsWith('_asc') ? 'ascending' as const : 'descending' as const
    return { ...column, aria, next, action }
  })
}
