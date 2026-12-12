import { useEffect } from 'react'
import { ActionIcon, Badge, Button, Group, Tooltip, useMantineColorScheme } from '@mantine/core'
import { IconLogout, IconMoon, IconSun, IconWifi } from '@tabler/icons-react'
import { relativeTime } from '../utils/dates'

export function Topbar({
  title,
  description,
  lastUpdatedAt,
  now,
  onLogout,
}: {
  title: string
  description: string
  lastUpdatedAt: Date | null
  now: number
  onLogout: () => Promise<void>
}) {
  const { colorScheme, setColorScheme } = useMantineColorScheme()

  useEffect(() => {
    document.documentElement.dataset.theme = colorScheme
    document.documentElement.style.colorScheme = colorScheme
    localStorage.setItem('fibrex-theme', colorScheme)
  }, [colorScheme])

  return (
    <header className="topbar">
      <div>
        <p className="eyebrow">Local network analytics</p>
        <h1>{title}</h1>
        <p className="page-subtitle">
          {description}
          {lastUpdatedAt && (
            <span className="last-updated"> Updated {relativeTime(lastUpdatedAt, now)}</span>
          )}
        </p>
      </div>
      <Group
        gap="xs"
        className="topbar-actions"
      >
        <Badge
          variant="light"
          color="teal"
          leftSection={<IconWifi size={12} />}
        >
          Local network
        </Badge>
        <Tooltip label={`Switch to ${colorScheme === 'dark' ? 'light' : 'dark'} theme`}>
          <ActionIcon
            variant="default"
            size="lg"
            aria-label={`Switch to ${colorScheme === 'dark' ? 'light' : 'dark'} theme`}
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <IconSun size={18} /> : <IconMoon size={18} />}
          </ActionIcon>
        </Tooltip>
        <Button
          variant="default"
          leftSection={<IconLogout size={16} />}
          onClick={() => void onLogout()}
        >
          Sign out
        </Button>
      </Group>
    </header>
  )
}
