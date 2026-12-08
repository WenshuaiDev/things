CREATE TABLE IF NOT EXISTS timeseries_migrations
(
    version UInt64,
    script String,
    sha256 FixedString(64),
    applied_at DateTime64(6, 'UTC') DEFAULT now64(6)
)
ENGINE = ReplacingMergeTree
ORDER BY (version, script, sha256)
SETTINGS non_replicated_deduplication_window = 1024, index_granularity = 8192
