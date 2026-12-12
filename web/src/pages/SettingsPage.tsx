import { Button, Divider, NumberInput } from '@mantine/core'
import { IconSettings } from '@tabler/icons-react'
import type { usePlanForm } from '../hooks/usePlanForm'
import { useRole } from '../role'
import type { PlanUsage } from '../types'

export function SettingsPage({
  planForm,
  planUsage,
}: {
  planForm: ReturnType<typeof usePlanForm>
  planUsage: PlanUsage | null
}) {
  const { canAdmin } = useRole()
  const { allowanceGB, billingDay, setAllowanceGB, setBillingDay, save } = planForm
  return (
    <section className="panel plan-settings">
      <div>
        <p className="panel-label">MTN allowance</p>
        <h2>Data plan</h2>
        <p className="settings-help">
          Keep projections accurate by matching your current MTN plan.
        </p>
      </div>
      <form onSubmit={(event) => void save(event)}>
        <NumberInput
          label="Allowance"
          description="Total plan size in gigabytes"
          min={0}
          step={10}
          decimalScale={1}
          suffix=" GB"
          value={allowanceGB}
          onChange={(value) => setAllowanceGB(value.toString())}
          placeholder="500 GB"
        />
        <NumberInput
          label="Billing cycle starts"
          description="Day of each month"
          min={1}
          max={28}
          value={billingDay}
          onChange={(value) => setBillingDay(value.toString())}
        />
        <Button
          color="dark"
          type="submit"
          disabled={!canAdmin}
          leftSection={<IconSettings size={17} />}
        >
          Save plan
        </Button>
      </form>
      <Divider my="lg" />
      <p className="settings-help">
        Alerts are evaluated at 50%, 75%, 90%, and 100%. Current cycle:{' '}
        {planUsage?.cycleStart ?? '—'} to {planUsage?.cycleEnd ?? '—'}.
      </p>
    </section>
  )
}
