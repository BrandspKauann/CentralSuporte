<template>
	<section
		v-if="connected || requestId"
		class="mt-5"
		aria-labelledby="whatsapp-send-heading"
	>
		<h2
			id="whatsapp-send-heading"
			class="has-text-weight-semibold mb-4"
		>
			{{ t('user.settings.whatsapp.send.heading') }}
		</h2>

		<p
			v-if="connected && !canSend && !requestId"
			role="status"
		>
			{{ t('user.settings.whatsapp.send.connectorUnavailable') }}
		</p>

		<form
			v-if="canSend && !requestId"
			@submit.prevent="submitMessage"
		>
			<div class="field">
				<label
					for="whatsapp-recipient"
					class="label"
				>
					{{ t('user.settings.whatsapp.send.recipient') }}
				</label>
				<div class="control">
					<input
						id="whatsapp-recipient"
						v-model="phone"
						class="input"
						type="tel"
						autocomplete="off"
						aria-describedby="whatsapp-recipient-help"
						required
					>
				</div>
				<p
					id="whatsapp-recipient-help"
					class="help"
				>
					{{ t('user.settings.whatsapp.send.phoneHelp') }}
				</p>
			</div>

			<div class="field">
				<label
					for="whatsapp-message"
					class="label"
				>
					{{ t('user.settings.whatsapp.send.message') }}
				</label>
				<div class="control">
					<textarea
						id="whatsapp-message"
						v-model="message"
						class="textarea"
						rows="5"
						:aria-invalid="messageLength > 2000"
						aria-describedby="whatsapp-message-help"
						required
					/>
				</div>
				<p
					id="whatsapp-message-help"
					class="help"
				>
					{{ t('user.settings.whatsapp.send.messageHelp') }}
				</p>
			</div>

			<XButton
				type="submit"
				:disabled="!validPhone || !validMessage"
			>
				{{ validPhone
					? t('user.settings.whatsapp.send.sendTo', {phone: normalizedPhone})
					: t('user.settings.whatsapp.send.submit') }}
			</XButton>
		</form>

		<div :class="{'mt-4': status}">
			<p role="status">
				{{ status ? t(statusMessages[status]) : '' }}
			</p>
			<XButton
				v-if="requestId && status === 'checkNeeded'"
				type="button"
				variant="secondary"
				class="mt-2"
				@click="checkStatus"
			>
				{{ t('user.settings.whatsapp.send.checkStatus') }}
			</XButton>
			<XButton
				v-if="requestId && canSend && (status === 'uncertain' || status === 'checkNeeded')"
				type="button"
				variant="tertiary"
				class="mt-2"
				@click="prepareNewMessage"
			>
				{{ t('user.settings.whatsapp.send.newMessage') }}
			</XButton>
		</div>
	</section>
</template>

<script setup lang="ts">
import {computed, onBeforeUnmount, ref, watch} from 'vue'
import {useI18n} from 'vue-i18n'
import XButton from '@/components/input/Button.vue'
import {ApiError} from '@/client/problem'
import {readWhatsAppMessage, requestWhatsAppMessage, type WhatsAppMessage} from '@/client/queries/whatsapp'

const props = defineProps<{
	connected: boolean
	canSend: boolean
	ownerId?: number
}>()

const {t} = useI18n({useScope: 'global'})

const statusMessages = {
	submitting: 'user.settings.whatsapp.send.submitting',
	checking: 'user.settings.whatsapp.send.checking',
	queued: 'user.settings.whatsapp.send.queued',
	sending: 'user.settings.whatsapp.send.sending',
	accepted: 'user.settings.whatsapp.send.accepted',
	rejected: 'user.settings.whatsapp.send.rejected',
	uncertain: 'user.settings.whatsapp.send.uncertain',
	checkNeeded: 'user.settings.whatsapp.send.checkNeeded',
	invalid: 'user.settings.whatsapp.send.invalid',
	busy: 'user.settings.whatsapp.send.busy',
} as const

const phone = ref('')
const message = ref('')
const requestId = ref<string>()
const status = ref<keyof typeof statusMessages>()
const normalizedPhone = computed(() => phone.value.replace(/[^0-9]/g, ''))
const validPhone = computed(() => /^\+?[0-9 ().-]+$/.test(phone.value.trim()) && /^[1-9]\d{7,14}$/.test(normalizedPhone.value))
const messageLength = computed(() => Array.from(message.value).length)
const validMessage = computed(() => message.value.trim().length > 0 && messageLength.value <= 2000)
const storageKey = computed(() => props.ownerId === undefined ? undefined : `whatsapp:send:${props.ownerId}`)
const interval = 2_500
const pollDuration = 90_000
const uuidV4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

let operation: AbortController | undefined
let pollTimer: number | undefined
let deadlineTimer: number | undefined

function storeRequest(id?: string) {
	requestId.value = id
	try {
		if (!storageKey.value) return
		if (id) sessionStorage.setItem(storageKey.value, id)
		else sessionStorage.removeItem(storageKey.value)
	} catch {
		// Keep the in-page send status when storage is unavailable.
	}
}

function stopWatching() {
	operation?.abort()
	window.clearTimeout(pollTimer)
	window.clearTimeout(deadlineTimer)
}

function startWatching() {
	stopWatching()
	operation = new AbortController()
	deadlineTimer = window.setTimeout(() => {
		stopWatching()
		status.value = 'checkNeeded'
	}, pollDuration)
	return operation.signal
}

function finish(result: WhatsAppMessage['state']) {
	stopWatching()
	status.value = result

	if (result === 'accepted') {
		phone.value = ''
		message.value = ''
	}
	if (result === 'accepted' || result === 'rejected') storeRequest()
}

function applyStatus(result: WhatsAppMessage, id: string) {
	if (result.request_id !== id || !result.state) return false
	if (result.state === 'queued' || result.state === 'sending') {
		status.value = result.state
		return false
	}
	finish(result.state)
	return true
}

function watchStatus(id: string, signal: AbortSignal) {
	if (signal.aborted) return
	pollTimer = window.setTimeout(async () => {
		try {
			const result = await readWhatsAppMessage(id, signal)
			if (signal.aborted) return

			if (applyStatus(result, id)) return
		} catch {
			// A lost response can follow a successful send. Keep this request ID.
		}

		watchStatus(id, signal)
	}, interval)
}

async function submitMessage() {
	if (!props.canSend || !validPhone.value || !validMessage.value || requestId.value) return

	const id = crypto.randomUUID()
	const signal = startWatching()
	storeRequest(id)
	status.value = 'submitting'
	try {
		const result = await requestWhatsAppMessage(id, normalizedPhone.value, message.value, signal)
		if (signal.aborted) return

		if (applyStatus(result, id)) return
	} catch (error) {
		if (signal.aborted) return
		if (error instanceof ApiError && [400, 401, 403, 422, 429].includes(error.status)) {
			stopWatching()
			storeRequest()
			status.value = error.status === 429 ? 'busy' : 'invalid'
			return
		}
	}
	watchStatus(id, signal)
}

function checkStatus() {
	const id = requestId.value
	if (!id) return
	status.value = 'checking'
	watchStatus(id, startWatching())
}

function prepareNewMessage() {
	stopWatching()
	phone.value = ''
	message.value = ''
	status.value = undefined
	storeRequest()
}

watch(() => props.connected, connected => {
	if (!connected || requestId.value || !storageKey.value) return

	try {
		const id = sessionStorage.getItem(storageKey.value)
		if (id && uuidV4.test(id)) {
			storeRequest(id)
			checkStatus()
		}
	} catch {
		// No previous send status available.
	}
}, {immediate: true})

onBeforeUnmount(stopWatching)
</script>
