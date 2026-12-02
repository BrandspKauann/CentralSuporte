import {queryOptions} from '@tanstack/vue-query'
import {whatsappConnection, whatsappMessageCreate, whatsappMessageStatus, whatsappPair} from '@/client/generated'
import {ApiError} from '@/client/problem'

export function isWhatsAppAccessDenied(error: unknown) {
	return error instanceof ApiError && [401, 403, 404].includes(error.status)
}

export async function readWhatsAppConnection(signal: AbortSignal) {
	return (await whatsappConnection({signal})).data
}

export async function requestWhatsAppQr(signal: AbortSignal) {
	return (await whatsappPair({signal})).data
}

export type WhatsAppConnection = Awaited<ReturnType<typeof readWhatsAppConnection>>

export async function requestWhatsAppMessage(requestId: string, phone: string, text: string, signal: AbortSignal) {
	return (await whatsappMessageCreate({
		body: {request_id: requestId, phone, text},
		signal,
	})).data
}

export async function readWhatsAppMessage(requestId: string, signal: AbortSignal) {
	return (await whatsappMessageStatus({path: {request_id: requestId}, signal})).data
}

export type WhatsAppMessage = Awaited<ReturnType<typeof readWhatsAppMessage>>

export function whatsAppSettingsAccessQuery(userId: number | undefined) {
	return queryOptions({
		queryKey: ['whatsapp', 'settings-access', userId],
		enabled: userId !== undefined,
		retry: false,
		queryFn: async ({signal}) => {
			try {
				await readWhatsAppConnection(signal)
				return true
			} catch (error) {
				if (isWhatsAppAccessDenied(error)) return false
				throw error
			}
		},
	})
}
