import type { Daily } from './api'

export const metrics = {
  requests:'请求', tokens:'Token', cost:'金额', failed:'失败', rate:'成功率', avg_ms:'耗时'
}
export type TrendMetric = keyof typeof metrics

function value(row:Daily, metric:TrendMetric) {
  const completed = row.success + row.failed
  if (metric === 'rate') return completed ? 100 * row.success / completed : null
  if (metric === 'avg_ms' && !completed) return null
  return row[metric]
}

// Bucket labels and the server's snapshot time are both in Shanghai local time.
// The comparison uses the same elapsed buckets even when its dates are in the past.
export function trendPoints(trend:Daily[], prior:Daily[]|undefined, metric:TrendMetric, asOf:string) {
  return trend.map((row,i) => {
    const future = row.date > asOf
    const partial = asOf.startsWith(row.date.slice(0,13))
    const old = prior?.[i]
    return {
      row, old, future, partial,
      current:future ? null : value(row,metric),
      previous:future || !old ? null : value(old,metric)
    }
  })
}

export function trendScale(metric:TrendMetric, values:(number|null)[]) {
  const samples = values.filter((n):n is number => n !== null)
  if (metric === 'rate') {
    // Zoom in on high success rates, keeping at least 5 percentage points visible.
    const low = Math.min(100,...samples)
    const step = [1,2,5,10,20].find(s=>100-5*s<=low)!
    return { base:100-5*step, top:100, count:5 }
  }
  const max = Math.max(0,...samples)
  if (!max) return { base:0, top:1, count:2 }
  const raw = max / 4
  const magnitude = 10 ** Math.floor(Math.log10(raw))
  const discrete = metric !== 'cost' && metric !== 'avg_ms'
  const step = [1,1.5,2,2.5,3,4,5,6,8,10].map(n=>n*magnitude)
    .find(n=>n>=raw && (!discrete || Number.isInteger(n))) ?? 1
  // Round away floating-point error before taking the ceiling at an exact tick.
  const count = Math.ceil(Number((max/step).toPrecision(12)))
  return { base:0, top:step*count, count }
}

// Coordinates are percentages in an SVG viewBox. Missing values break the line.
export function trendPath(heights:(number|null)[]) {
  return heights.map((h,i) => {
    if (h === null) return ''
    const command = i === 0 || heights[i-1] === null ? 'M' : 'L'
    return command + (100*(i+.5)/heights.length) + ',' + (100-h)
  }).join('')
}
