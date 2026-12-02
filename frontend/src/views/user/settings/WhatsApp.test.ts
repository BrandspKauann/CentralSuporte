import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {flushPromises, mount, type VueWrapper} from '@vue/test-utils'
import {createI18n} from 'vue-i18n'
import {createPinia, setActivePinia} from 'pinia'
import en from '@/i18n/lang/en.json'
import WhatsApp from './WhatsApp.vue'

const api = vi.hoisted(() => ({
	whatsappConnection: vi.fn(),
	whatsappPair: vi.fn(),
	whatsappMessageCreate: vi.fn(),
	whatsappMessageStatus: vi.fn(),
}))
vi.mock('@/client/generated', () => api)
vi.mock('@/composables/useTitle', () => ({useTitle: vi.fn()}))

const pairing = {available: true, state: 'pairing'}
const qr = 'data:image/png;base64,iVBORw0KGgo='
const generateLabel = en.user.settings.whatsapp.generate

let wrapper: VueWrapper | undefined

async function mountSettings() {
	wrapper = mount(WhatsApp, {
		global: {
			plugins: [createI18n({legacy: false, locale: 'en', messages: {en}})],
			stubs: {
				Card: {template: '<div><slot /></div>'},
				XButton: {template: '<button><slot /></button>'},
			},
		},
	})
	await flushPromises()
	return wrapper
}

beforeEach(() => {
	setActivePinia(createPinia())
	vi.useFakeTimers({toFake: ['Date', 'setTimeout', 'clearTimeout']})
	api.whatsappConnection.mockReset()
	api.whatsappConnection.mockResolvedValue({data: pairing})
	api.whatsappMessageCreate.mockReset()
	api.whatsappMessageStatus.mockReset()
	api.whatsappPair.mockReset()
	api.whatsappPair.mockResolvedValue({data: pairing})
})

afterEach(() => {
	wrapper?.unmount()
	wrapper = undefined
	vi.useRealTimers()
})

describe('WhatsApp settings', () => {
	it('only exposes a delayed QR after a manual pairing request and removes it on connection', async () => {
		const qrPayload = {...pairing, qr, qr_expires_at: new Date(Date.now() + 30_000).toISOString()}
		api.whatsappConnection
			.mockResolvedValueOnce({data: qrPayload})
			.mockResolvedValueOnce({data: pairing})
			.mockResolvedValueOnce({data: qrPayload})
			.mockResolvedValueOnce({data: {available: true, state: 'connected'}})

		const view = await mountSettings()
		await vi.advanceTimersByTimeAsync(4_000)
		expect(view.find('img').exists()).toBe(false)
		expect(api.whatsappConnection).toHaveBeenCalledTimes(1)
		expect(api.whatsappPair).not.toHaveBeenCalled()

		const generate = view.get('button')
		expect(generate.text()).toBe(generateLabel)
		await generate.trigger('click')
		await flushPromises()
		expect(api.whatsappPair).toHaveBeenCalledOnce()
		expect(view.get('[role="status"]').text()).toBe(en.user.settings.whatsapp.pairing)
		await vi.advanceTimersByTimeAsync(4_000)
		expect(view.get('img').attributes('src')).toBe(qr)
		await vi.advanceTimersByTimeAsync(2_000)
		expect(view.find('img').exists()).toBe(false)
		expect(view.get('[role="status"]').text()).toBe(en.user.settings.whatsapp.connected)
		await vi.advanceTimersByTimeAsync(4_000)
		expect(api.whatsappConnection).toHaveBeenCalledTimes(4)
	})

	it('expires a visible code even if the relay remains in pairing', async () => {
		api.whatsappConnection.mockResolvedValueOnce({data: {available: true, state: 'idle'}})
		api.whatsappConnection.mockImplementationOnce(async () => ({
			data: {...pairing, qr, qr_expires_at: new Date(Date.now() + 500).toISOString()},
		}))
		const view = await mountSettings()
		await view.get('button').trigger('click')
		await flushPromises()
		await vi.advanceTimersByTimeAsync(2_000)
		expect(view.get('img').attributes('src')).toBe(qr)
		await vi.advanceTimersByTimeAsync(500)
		expect(view.find('img').exists()).toBe(false)
		expect(view.get('[role="status"]').text()).toBe(en.user.settings.whatsapp.expired)
		await vi.advanceTimersByTimeAsync(4_000)
		expect(api.whatsappConnection).toHaveBeenCalledTimes(2)
	})

	it('ends the pending request after two minutes and cancels polling when the user leaves', async () => {
		const view = await mountSettings()
		await view.get('button').trigger('click')
		await flushPromises()
		await vi.advanceTimersByTimeAsync(120_000)
		expect(view.get('[role="status"]').text()).toBe(en.user.settings.whatsapp.expired)
		const generate = view.findAll('button').find(button => button.text() === generateLabel)!
		await generate.trigger('click')
		await flushPromises()
		const callsBeforeUnmount = api.whatsappConnection.mock.calls.length
		view.unmount()
		wrapper = undefined
		await vi.advanceTimersByTimeAsync(4_000)
		expect(api.whatsappConnection).toHaveBeenCalledTimes(callsBeforeUnmount)
	})

	it('sends once to the displayed number and waits for WhatsApp confirmation', async () => {
		api.whatsappConnection.mockResolvedValueOnce({data: {available: true, state: 'connected', can_send: true}})
		api.whatsappMessageCreate.mockImplementationOnce(async ({body}) => ({
			data: {request_id: body.request_id, state: 'queued'},
		}))
		api.whatsappMessageStatus.mockImplementationOnce(async ({path}) => ({
			data: {request_id: path.request_id, state: 'accepted'},
		}))

		const view = await mountSettings()
		await view.get('#whatsapp-recipient').setValue('+55 (11) 99999-0000')
		await view.get('#whatsapp-message').setValue('  A mensagem revisada.  ')
		expect(view.get('button[type="submit"]').text()).toBe('Send to +5511999990000')
		await view.get('form').trigger('submit')
		await flushPromises()
		expect(view.text()).toContain(en.user.settings.whatsapp.send.queued)
		expect(view.text()).not.toContain(en.user.settings.whatsapp.send.accepted)
		expect(view.find('form').exists()).toBe(false)

		await vi.advanceTimersByTimeAsync(2_500)
		expect(view.text()).toContain(en.user.settings.whatsapp.send.accepted)
		expect(api.whatsappMessageCreate).toHaveBeenCalledTimes(1)
		expect(api.whatsappMessageCreate.mock.calls[0][0].body).toMatchObject({
			phone: '5511999990000',
			text: '  A mensagem revisada.  ',
		})
	})

	it('checks the same message after an interrupted response without sending again', async () => {
		api.whatsappConnection.mockResolvedValueOnce({data: {available: true, state: 'connected', can_send: true}})
		api.whatsappMessageCreate.mockRejectedValueOnce(new Error('connection dropped'))
		api.whatsappMessageStatus.mockImplementationOnce(async ({path}) => ({
			data: {request_id: path.request_id, state: 'uncertain'},
		}))

		const view = await mountSettings()
		await view.get('#whatsapp-recipient').setValue('+5511999990000')
		await view.get('#whatsapp-message').setValue('Mensagem revisada.')
		await view.get('form').trigger('submit')
		await vi.advanceTimersByTimeAsync(2_500)
		expect(view.text()).toContain(en.user.settings.whatsapp.send.uncertain)
		expect(view.find('form').exists()).toBe(false)
		expect(api.whatsappMessageStatus.mock.calls[0][0].path.request_id)
			.toBe(api.whatsappMessageCreate.mock.calls[0][0].body.request_id)
		await vi.advanceTimersByTimeAsync(5_000)
		expect(api.whatsappMessageCreate).toHaveBeenCalledTimes(1)
		expect(api.whatsappMessageStatus).toHaveBeenCalledTimes(1)
	})
})
