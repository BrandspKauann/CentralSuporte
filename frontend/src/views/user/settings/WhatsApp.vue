<template>
	<Card :title="t('user.settings.whatsapp.title')">
		<template v-if="qr">
			<p role="status">
				{{ t('user.settings.whatsapp.scan') }}
			</p>
			<img
				:src="qr"
				:alt="t('user.settings.whatsapp.qrAlt')"
				class="whatsapp-qr mt-4"
				width="256"
				height="256"
			>
		</template>
		<p
			v-else
			role="status"
		>
			{{ t(statusMessages[state]) }}
		</p>
		<XButton
			v-if="canGenerateQr"
			class="mt-4"
			@click="generateQr"
		>
			{{ t('user.settings.whatsapp.generate') }}
		</XButton>
		<XButton
			v-if="state === 'unavailable' || state === 'expired' || state === 'connected'"
			class="mt-4"
			variant="secondary"
			@click="checkConnection"
		>
			{{ t('user.settings.whatsapp.check') }}
		</XButton>
		<WhatsAppSendMessage
			:key="authStore.info?.id"
			:connected="state === 'connected'"
			:can-send="canSendMessage"
			:owner-id="authStore.info?.id"
		/>
	</Card>
</template>

<script setup lang="ts">
import {computed, onBeforeUnmount, onMounted, ref, watch} from 'vue'
import {useI18n} from 'vue-i18n'
import XButton from '@/components/input/Button.vue'
import WhatsAppSendMessage from './WhatsAppSendMessage.vue'
import {
	isWhatsAppAccessDenied,
	readWhatsAppConnection,
	requestWhatsAppQr,
	type WhatsAppConnection,
} from '@/client/queries/whatsapp'
import {useTitle} from '@/composables/useTitle'
import {useAuthStore} from '@/stores/auth'

const statusMessages = {
	checking: 'user.settings.whatsapp.checking',
	unavailable: 'user.settings.whatsapp.unavailable',
	denied: 'user.settings.whatsapp.denied',
	idle: 'user.settings.whatsapp.idle',
	pairing: 'user.settings.whatsapp.pairing',
	connected: 'user.settings.whatsapp.connected',
	expired: 'user.settings.whatsapp.expired',
} as const

const {t} = useI18n({useScope: 'global'})
useTitle(() => t('user.settings.whatsapp.title'))

const authStore = useAuthStore()
const state = ref<keyof typeof statusMessages>('checking')
const qr = ref('')
const canSendMessage = ref(false)
const maximumPairingTime = 120_000
const maximumQrAge = 45_000
const qrPrefix = 'data:image/png;base64,'
const pollInterval = 2_000
const canGenerateQr = computed(() => state.value === 'idle' || state.value === 'expired')

let controller: AbortController | undefined
let pollTimer: number | undefined
let expireTimer: number | undefined
let qrExpiresAt = 0

function clearPairing() {
	window.clearTimeout(pollTimer)
	window.clearTimeout(expireTimer)
	pollTimer = undefined
	expireTimer = undefined
	qrExpiresAt = 0
	qr.value = ''
}

function stopCurrentOperation() {
	controller?.abort()
	clearPairing()
}

function newOperation() {
	stopCurrentOperation()
	controller = new AbortController()
	return controller.signal
}

function showError(error: unknown, signal: AbortSignal) {
	if (signal.aborted) return
	clearPairing()
	state.value = isWhatsAppAccessDenied(error) ? 'denied' : 'unavailable'
}

function showConnection(connection: WhatsAppConnection) {
	clearPairing()
	canSendMessage.value = connection.can_send === true
	state.value = !connection.available
		? 'unavailable'
		: connection.state === 'connected' ? 'connected' : 'idle'
}

async function checkConnection() {
	const signal = newOperation()
	state.value = 'checking'
	canSendMessage.value = false
	try {
		const connection = await readWhatsAppConnection(signal)
		if (!signal.aborted) showConnection(connection)
	} catch (error) {
		showError(error, signal)
	}
}

function expirePairing() {
	stopCurrentOperation()
	state.value = 'expired'
}

function continuePairing(connection: WhatsAppConnection, deadline: number, signal: AbortSignal) {
	if (signal.aborted) return
	if (!connection.available || connection.state !== 'pairing') {
		showConnection(connection)
		return
	}

	const now = Date.now()
	if (now >= deadline || (qrExpiresAt && now >= qrExpiresAt)) {
		expirePairing()
		return
	}

	const code = connection.qr
	const providerExpiry = Date.parse(connection.qr_expires_at ?? '')
	if (code?.startsWith(qrPrefix) && code.length <= 262_166 &&
		/^[A-Za-z0-9+/]+={0,2}$/.test(code.slice(qrPrefix.length)) && providerExpiry > now) {
		const localExpiry = code === qr.value ? qrExpiresAt : now + maximumQrAge
		qrExpiresAt = Math.min(providerExpiry, deadline, localExpiry)
		qr.value = code
	} else {
		qr.value = ''
		qrExpiresAt = 0
	}

	const expiresAt = qrExpiresAt || deadline
	window.clearTimeout(expireTimer)
	expireTimer = window.setTimeout(expirePairing, expiresAt - now)
	pollTimer = window.setTimeout(async () => {
		if (signal.aborted) return
		if (Date.now() >= expiresAt) {
			expirePairing()
			return
		}
		try {
			continuePairing(await readWhatsAppConnection(signal), deadline, signal)
		} catch (error) {
			showError(error, signal)
		}
	}, Math.min(pollInterval, expiresAt - now))
}

async function generateQr() {
	if (!canGenerateQr.value) return
	const signal = newOperation()
	const deadline = Date.now() + maximumPairingTime
	state.value = 'pairing'
	expireTimer = window.setTimeout(expirePairing, maximumPairingTime)

	try {
		continuePairing(await requestWhatsAppQr(signal), deadline, signal)
	} catch (error) {
		showError(error, signal)
	}
}

watch(() => authStore.info?.id, checkConnection)
onMounted(checkConnection)
onBeforeUnmount(stopCurrentOperation)
</script>

<style scoped>
.whatsapp-qr {
	display: block;
	max-inline-size: 100%;
	block-size: auto;
	image-rendering: pixelated;
}
</style>
