package main

import "gorm.io/gorm"

type usageQuality struct {
	P50Ms      int64           `json:"p50_ms"`
	P95Ms      int64           `json:"p95_ms"`
	P99Ms      int64           `json:"p99_ms"`
	MaxMs      int64           `json:"max_ms"`
	PeakRPM    int64           `json:"peak_rpm"`
	PeakRPMAt  string          `json:"peak_rpm_at"`
	PeakTPM    int64           `json:"peak_tpm"`
	PeakTPMAt  string          `json:"peak_tpm_at"`
	Employees  int64           `json:"employees"`
	Models     int64           `json:"models"`
	Channels   int64           `json:"channels"`
	Incomplete int64           `json:"incomplete"`
	Statuses   []usageStatus   `json:"statuses"`
	Heatmap    []usageHeatCell `json:"heatmap"`
}

type usageStatus struct {
	Status   int   `json:"status"`
	Requests int64 `json:"requests"`
}

type usageHeatCell struct {
	Weekday  int     `json:"weekday"`
	Hour     int     `json:"hour"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Failed   int64   `json:"failed"`
	Cost     float64 `json:"cost" gorm:"-"`
	Amount   int64   `json:"-"`
	MaxRPM   int64   `json:"-"`
	MaxTPM   int64   `json:"-"`
	RPMAt    string  `json:"-"`
	TPMAt    string  `json:"-"`
}

func emptyUsageQuality() usageQuality {
	return usageQuality{Statuses: []usageStatus{}, Heatmap: []usageHeatCell{}}
}

func loadUsageQuality(base *gorm.DB) (usageQuality, error) {
	q := emptyUsageQuality()
	base = base.Session(&gorm.Session{})
	if err := base.Select("status, COUNT(*) AS requests").Group("status").
		Order("requests DESC, status").Scan(&q.Statuses).Error; err != nil || len(q.Statuses) == 0 {
		return q, err
	}

	// Use separate namespaces for identified channels and historical labels.
	err := base.Select(`COUNT(DISTINCT NULLIF(employee_id,0)),
		COUNT(DISTINCT NULLIF(model COLLATE utf8mb4_bin,'')),
		COUNT(DISTINCT NULLIF(channel_id,0)) +
		COUNT(DISTINCT IF(channel_id=0,NULLIF(channel COLLATE utf8mb4_bin,''),NULL)),
		COUNT(IF(`+incompleteCallSQL+`,1,NULL))`).
		Row().Scan(&q.Employees, &q.Models, &q.Channels, &q.Incomplete)
	if err != nil {
		return q, err
	}

	// Nearest rank is the first duration whose cumulative count reaches the
	// requested fraction. Sort distinct durations, including genuine 0 ms calls.
	durations := base.Where("status <> 0 AND duration_ms IS NOT NULL").Select(`duration_ms,
		SUM(COUNT(*)) OVER (ORDER BY duration_ms) AS cumulative,
		SUM(COUNT(*)) OVER () AS total`).Group("duration_ms")
	err = base.Session(&gorm.Session{NewDB: true}).Table("(?) AS d", durations).
		Select(`COALESCE(MIN(IF(cumulative*100 >= total*50,duration_ms,NULL)),0),
			COALESCE(MIN(IF(cumulative*100 >= total*95,duration_ms,NULL)),0),
			COALESCE(MIN(IF(cumulative*100 >= total*99,duration_ms,NULL)),0),
			COALESCE(MAX(duration_ms),0)`).Row().Scan(&q.P50Ms, &q.P95Ms, &q.P99Ms, &q.MaxMs)
	if err != nil {
		return q, err
	}

	// Reuse the same minute buckets for peaks and the weekly heatmap.
	// Only the (at most) 168 occupied weekday/hour cells leave MySQL.
	minutes := base.Select(`DATE_FORMAT(created_at,'%Y-%m-%d %H:%i') AS stamp,
		WEEKDAY(MIN(created_at)) AS weekday, HOUR(MIN(created_at)) AS hour,
		COUNT(*) AS requests, SUM(input_tokens+output_tokens) AS tokens,
		SUM(amount) AS amount, COUNT(IF(status<>0 AND status NOT BETWEEN 200 AND 299,1,NULL)) AS failed,
		MAX(COUNT(*)) OVER () AS peak_requests, MAX(SUM(input_tokens+output_tokens)) OVER () AS peak_tokens`).
		Group("stamp")
	err = base.Session(&gorm.Session{NewDB: true}).Table("(?) AS m", minutes).
		Select(`weekday, hour, SUM(requests) AS requests, SUM(tokens) AS tokens,
			SUM(amount) AS amount, SUM(failed) AS failed,
			MAX(requests) AS max_rpm, MAX(tokens) AS max_tpm,
			MIN(IF(requests=peak_requests,stamp,NULL)) AS rpm_at,
			MIN(IF(tokens=peak_tokens,stamp,NULL)) AS tpm_at`).
		Group("weekday, hour").Order("weekday, hour").Scan(&q.Heatmap).Error
	if err != nil {
		return q, err
	}
	for i := range q.Heatmap {
		cell := &q.Heatmap[i]
		cell.Cost = dollars(cell.Amount)
		// ISO minute stamps sort chronologically, including across weeks.
		if cell.RPMAt != "" && (q.PeakRPMAt == "" || cell.RPMAt < q.PeakRPMAt) {
			q.PeakRPM, q.PeakRPMAt = cell.MaxRPM, cell.RPMAt
		}
		if cell.TPMAt != "" && (q.PeakTPMAt == "" || cell.TPMAt < q.PeakTPMAt) {
			q.PeakTPM, q.PeakTPMAt = cell.MaxTPM, cell.TPMAt
		}
	}
	return q, nil
}
