package httpapi

import "context"

// dataSource returns the source whose data the API reads and writes requests for. It is
// resolved from the database (see store.SourceResolver), so an API whose ROUTER_ADAPTER
// differs from the worker's still shows the worker's data. The source is the worker's
// adapter name, so it also answers adapter questions (capabilities, collect, scan, block);
// the API never runs an adapter itself, and cfg.RouterAdapter is only the fallback.
func (a *api) dataSource(ctx context.Context) string {
	if a.sources == nil {
		return a.cfg.RouterAdapter
	}
	source, err := a.sources.Source(ctx)
	if err != nil && a.logger != nil {
		a.logger.Warn("resolve data source; using fallback", "source", source, "error", err)
	}
	return source
}
