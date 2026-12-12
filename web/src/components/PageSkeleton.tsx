import { Skeleton } from '@mantine/core'

/** Placeholder for a page whose code or data is still loading. */
export function PageSkeleton() {
  return (
    <section
      className="loading-grid"
      aria-label="Loading page"
    >
      {Array.from({ length: 4 }, (_, index) => (
        <Skeleton
          key={index}
          height={150}
          radius="lg"
        />
      ))}
    </section>
  )
}
