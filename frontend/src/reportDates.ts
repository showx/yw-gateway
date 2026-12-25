export const dashboardDefault = '今天'

export function reportRange(label:string=dashboardDefault, now=new Date()) {
  const day = new Date(now.toLocaleDateString('sv-SE',{timeZone:'Asia/Shanghai'})+'T00:00:00Z')
  const date = (offset:number) => new Date(day.getTime()+offset*86400000).toISOString().slice(0,10)
  const first=1-day.getUTCDate()
  switch(label) {
    case '昨天':return {from:date(-1),to:date(-1)}
    case '近 7 天':return {from:date(-6),to:date(0)}
    case '近 30 天':return {from:date(-29),to:date(0)}
    case '本周':return {from:date(-((day.getUTCDay()+6)%7)),to:date(0)}
    case '上月':return {from:date(first-1).slice(0,7)+'-01',to:date(first-1)}
    case '本月':return {from:date(first),to:date(0)}
    default:return {from:date(0),to:date(0)}
  }
}

// Only the saved dashboard URL can omit the dates. Statistics, exports
// and links into the call log always use the actual date being displayed.
export function dashboardViewParams(filters:Record<string,string>, followToday:boolean) {
  const params=new URLSearchParams(filters)
  if (followToday) {
    params.delete('from')
    params.delete('to')
  }
  return params
}
