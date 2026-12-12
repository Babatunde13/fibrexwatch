import { useState, type FormEvent } from 'react'
import { notifications } from '@mantine/notifications'
import { getPlanUsage, saveDataPlan } from '../api'
import type { DataPlan, PlanUsage } from '../types'

/** Data-plan form. It lives above the page, so unsaved edits survive visiting another page. */
export function usePlanForm(
  dataPlan: DataPlan | null,
  onSaved: (dataPlan: DataPlan, planUsage?: PlanUsage) => void,
) {
  // Null until the user edits the field; the saved plan is shown until then.
  const [editedAllowance, setAllowanceGB] = useState<string | null>(null)
  const [editedBillingDay, setBillingDay] = useState<string | null>(null)
  const savedAllowance = dataPlan?.allowanceBytes
    ? (dataPlan.allowanceBytes / 1024 ** 3).toString()
    : ''
  const allowanceGB = editedAllowance ?? savedAllowance
  const billingDay = editedBillingDay ?? (dataPlan?.billingDay ?? 1).toString()

  const save = async (event: FormEvent) => {
    event.preventDefault()
    let saved = false
    try {
      const plan = await saveDataPlan({
        allowanceBytes: Math.round(Number(allowanceGB) * 1024 ** 3),
        billingDay: Number(billingDay),
        alertThresholds: dataPlan?.alertThresholds ?? [50, 75, 90, 100],
      })
      saved = true
      onSaved(plan)
      onSaved(plan, await getPlanUsage())
    } catch (error) {
      notifications.show({
        title: saved ? 'Plan saved, but its usage could not be reloaded' : 'Could not save plan',
        message: error instanceof Error ? error.message : 'Could not reach the API.',
        color: 'red',
      })
    }
  }

  return { allowanceGB, billingDay, setAllowanceGB, setBillingDay, save }
}
