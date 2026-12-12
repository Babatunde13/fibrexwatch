import { useCallback, useEffect, useState } from 'react'
import { pageRoutes, routeFromPath, type PageRoute } from '../routes'

/** Keeps the current page in step with the address bar, the back button and the page title. */
export function usePage() {
  const [page, setPage] = useState<PageRoute>(() => routeFromPath(window.location.pathname))
  const route = pageRoutes.find((item) => item.page === page) ?? pageRoutes[0]

  useEffect(() => {
    const handlePopState = () => setPage(routeFromPath(window.location.pathname))
    window.addEventListener('popstate', handlePopState)
    return () => window.removeEventListener('popstate', handlePopState)
  }, [])

  useEffect(() => {
    document.title = `${route.title} · FibreX`
    window.scrollTo({ top: 0, behavior: 'instant' })
  }, [route.title])

  const openPage = useCallback((nextPage: PageRoute, path: string) => {
    if (window.location.pathname !== path) window.history.pushState({}, '', path)
    setPage(nextPage)
  }, [])

  return { page, route, openPage }
}
