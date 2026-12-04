/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { useEffect, useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { channelsQueryKeys } from '../../lib'
import { channelSchema, type Channel, type KeyStatus } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'

let client: QueryClient

const sequentialChannel = channelSchema.parse({
  id: 7,
  name: 'Pooled channel',
  type: 1,
  key: '',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  models: 'gpt-4o',
  group: 'default',
  channel_info: {
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_mode: 'sequential',
  },
})

const keys: KeyStatus[] = [
  {
    index: 0,
    status: 1,
    key_preview: 'sk-first...',
    used_quota: 1_500_000,
    balance_failures: 2,
  },
  {
    index: 1,
    status: 3,
    key_preview: 'sk-second...',
    reason: 'Insufficient Balance',
    used_quota: 250_000,
    balance_failures: 0,
  },
]

function DialogHarness(props: { sensitiveVisible: boolean }) {
  const { currentRow, setCurrentRow, setSensitiveVisible } = useChannels()
  useEffect(() => {
    setCurrentRow(sequentialChannel)
    setSensitiveVisible(props.sensitiveVisible)
  }, [setCurrentRow, setSensitiveVisible, props.sensitiveVisible])
  if (!currentRow) return null
  return <MultiKeyManageDialog open onOpenChange={() => undefined} />
}

function renderDialog(sensitiveVisible: boolean) {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        keys,
        total: keys.length,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 1,
        manual_disabled_count: 0,
        auto_disabled_count: 1,
        balance_failure_threshold: 5,
      },
    },
  })
  render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <DialogHarness sensitiveVisible={sensitiveVisible} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'USD',
      quotaPerUnit: 500_000,
    },
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
})

afterEach(async () => {
  vi.restoreAllMocks()
  client.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  useAuthStore.getState().auth.reset()
  await i18next.changeLanguage('en')
})

test('key manager shows each key used quota and the balance failure streak of enabled keys', async () => {
  renderDialog(true)

  const firstRow = await screen.findByRole('row', { name: /^#1 / })
  const secondRow = screen.getByRole('row', { name: /^#2 / })
  // 1,500,000 and 250,000 quota at 500,000 quota per USD.
  expect(within(firstRow).getByText('$3')).toBeVisible()
  expect(within(firstRow).getByText('Balance failures: 2/5')).toBeVisible()
  expect(within(secondRow).getByText('$0.5')).toBeVisible()
  expect(
    within(secondRow).queryByText(/Balance failures/)
  ).not.toBeInTheDocument()
  expect(api.post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 7, action: 'get_key_status' }),
    expect.anything()
  )
})

test('key manager masks per-key used quota while sensitive information is hidden', async () => {
  renderDialog(false)

  const firstRow = await screen.findByRole('row', { name: /^#1 / })
  expect(within(firstRow).getByText('••••')).toBeVisible()
  expect(screen.queryByText('$3')).not.toBeInTheDocument()
})

test('testing a key sends that key index and shows the result on its row only', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, message: '', time: 1.234 },
  })
  const user = userEvent.setup()
  renderDialog(true)

  const secondRow = await screen.findByRole('row', { name: /^#2 / })
  await user.click(within(secondRow).getByRole('button', { name: 'Test' }))

  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({ params: { key_index: 1 } })
  )
  expect(
    await within(secondRow).findByText('Test passed · 1.23s')
  ).toBeVisible()
  const firstRow = screen.getByRole('row', { name: /^#1 / })
  expect(within(firstRow).queryByText(/Test passed/)).not.toBeInTheDocument()
})

test('a failed key test marks the row and keeps the upstream error as its title', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: false,
      message: 'invalid_grant: account not found',
      time: 0.4,
    },
  })
  const user = userEvent.setup()
  renderDialog(true)

  const firstRow = await screen.findByRole('row', { name: /^#1 / })
  await user.click(within(firstRow).getByRole('button', { name: 'Test' }))

  const failure = await within(firstRow).findByText('Test failed')
  expect(failure.closest('[data-slot="status-badge"]')).toHaveAttribute(
    'title',
    'invalid_grant: account not found'
  )
  await waitFor(() =>
    expect(within(firstRow).getByRole('button', { name: 'Test' })).toBeEnabled()
  )
})

test('disabling one enabled key after confirming sends disable_key for that index', async () => {
  const user = userEvent.setup()
  renderDialog(true)

  const firstRow = await screen.findByRole('row', { name: /^#1 / })
  const secondRow = screen.getByRole('row', { name: /^#2 / })
  expect(
    within(secondRow).getByRole('button', { name: 'Enable' })
  ).toBeVisible()
  await user.click(within(firstRow).getByRole('button', { name: 'Disable' }))
  await user.click(await screen.findByRole('button', { name: 'Continue' }))

  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      { channel_id: 7, action: 'disable_key', key_index: 0 },
      expect.anything()
    )
  )
})

test('the actions column stays pinned to the right edge while the table scrolls', async () => {
  renderDialog(true)

  const firstRow = await screen.findByRole('row', { name: /^#1 / })
  const header = screen.getByRole('columnheader', { name: 'Actions' })
  const actionsCell = within(firstRow)
    .getByRole('button', { name: 'Test' })
    .closest('td')
  expect(header).toHaveClass('sticky', 'right-0')
  expect(actionsCell).toHaveClass('sticky', 'right-0')
})

const multiKeyChannel = {
  id: 7,
  type: 61,
  key: '',
  name: 'Account Live',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  channel_info: {
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
}

function keyStatusResponse(keys: KeyStatus[]) {
  const enabled = keys.filter((key) => key.status === 1).length
  return {
    data: {
      success: true,
      data: {
        keys,
        total: keys.length,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: enabled,
        manual_disabled_count: 0,
        auto_disabled_count: keys.length - enabled,
      },
    },
  }
}

function OpenDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <MultiKeyManageDialog open onOpenChange={() => {}} />
}

test('translates the disabled reasons the server writes and shows upstream text as written', async () => {
  i18next.addResourceBundle('zhCN', 'translation', {
    'Plugin credential needs a new login': '插件凭证需要重新登录',
  })
  await i18next.changeLanguage('zhCN')
  const upstream = 'upstream said {{bad}}'
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        keys: [
          {
            index: 0,
            status: 3,
            disabled_time: 1,
            reason: 'Plugin credential needs a new login',
          },
          { index: 1, status: 3, disabled_time: 1, reason: upstream },
        ],
        total: 2,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 0,
        manual_disabled_count: 0,
        auto_disabled_count: 2,
      },
    },
  })
  const channel = channelSchema.parse(multiKeyChannel)

  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  expect(await screen.findByText('插件凭证需要重新登录')).toBeInTheDocument()
  expect(screen.getByText(upstream)).toBeInTheDocument()
})

/** Opens Manage Keys from inside another dialog, as the channel drawer does. */
function ManageKeysInsideDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  const [editOpen, setEditOpen] = useState(true)
  const [manageOpen, setManageOpen] = useState(false)
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return (
    <Dialog open={editOpen} onOpenChange={setEditOpen} title='Edit Channel'>
      <Button onClick={() => setManageOpen(true)}>Manage Keys</Button>
      <MultiKeyManageDialog open={manageOpen} onOpenChange={setManageOpen} />
    </Dialog>
  )
}

test('after a key is deleted, Escape closes Manage Keys and not the dialog that opened it', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post')
  post
    .mockResolvedValueOnce(
      keyStatusResponse([
        { index: 0, status: 1 },
        { index: 1, status: 1 },
      ])
    )
    .mockResolvedValueOnce({ data: { success: true, message: '' } })
    .mockResolvedValueOnce(keyStatusResponse([{ index: 0, status: 1 }]))
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  const user = userEvent.setup()

  render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ManageKeysInsideDialog
          channel={channelSchema.parse(multiKeyChannel)}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
  const manage = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  const row = await within(manage).findByRole('row', { name: /^#2\s/ })
  await user.click(within(row).getByRole('button', { name: 'Delete' }))
  await user.click(await screen.findByRole('button', { name: 'Continue' }))

  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(within(manage).queryByText('#2')).not.toBeInTheDocument()
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/channel/multi_key/manage',
    { channel_id: 7, action: 'delete_key', key_index: 1 },
    expect.anything()
  )
  // The credential panel in the edit drawer shows the lines that are left.
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: channelsQueryKeys.pluginCredentials(7),
  })
  await waitFor(() =>
    expect(manage.contains(document.activeElement)).toBe(true)
  )

  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: /Multi-Key Management/ })
    ).not.toBeInTheDocument()
  )
  expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
})

test('a plugin channel shows each key its own balance', async () => {
  vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      { index: 0, status: 1 },
      { index: 1, status: 1 },
      { index: 2, status: 1 },
    ])
  )
  const channel = channelSchema.parse({
    ...multiKeyChannel,
    channel_info: { ...multiKeyChannel.channel_info, multi_key_size: 3 },
    balance_detail: {
      amount: null,
      currency: 'USD',
      unlimited: false,
      windows: [],
      keys: {
        '0': { amount: 42, currency: 'CNY', unlimited: false, windows: [] },
        '1': {
          amount: null,
          currency: 'USD',
          unlimited: false,
          windows: [{ name: 'Daily', used: 30, limit: 40 }],
          error: 'Key rejected by upstream',
        },
      },
    },
  })

  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const first = await screen.findByRole('row', { name: /^#1\s/ })
  expect(within(first).getByText('CN¥42')).toBeInTheDocument()
  const second = screen.getByRole('row', { name: /^#2\s/ })
  expect(within(second).getByText('75% used')).toBeInTheDocument()
  expect(within(second).getByText('Daily: 30 / 40')).toBeInTheDocument()
  expect(
    within(second).getByText('Last error: Key rejected by upstream')
  ).toBeInTheDocument()
  const balanceColumn = screen
    .getAllByRole('columnheader')
    .findIndex((header) => header.textContent === 'Balance')
  const third = screen.getByRole('row', { name: /^#3\s/ })
  expect(within(third).getAllByRole('cell')[balanceColumn]).toHaveTextContent(
    /^-$/
  )
})
