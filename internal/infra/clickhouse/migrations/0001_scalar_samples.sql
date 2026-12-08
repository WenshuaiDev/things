CREATE TABLE IF NOT EXISTS scalar_samples
(
    point_id UUID,
    observed_at DateTime64(6, 'UTC') CODEC(Delta(8), ZSTD(1)),
    value Float64 CODEC(Gorilla(8), ZSTD(1)),
    version UInt64
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/things/{shard}/{{.DatabasePath}}/scalar_samples', '{replica}', version){{else}}ReplacingMergeTree(version){{end}}
PARTITION BY toYYYYMM(observed_at)
ORDER BY (point_id, observed_at)
SETTINGS {{if .Replicated}}replicated_deduplication_window{{else}}non_replicated_deduplication_window{{end}} = 1024, index_granularity = 8192
