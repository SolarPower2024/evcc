package metrics

// Recovering reports whether the counter still waits to write the catch-up slot of
// a restart, which the gap fill after a restart waits for (core/site_gapfill.go)
func (c *Collector) Recovering() bool {
	return c.restored
}
