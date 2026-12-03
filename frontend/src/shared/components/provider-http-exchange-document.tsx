import { HttpRequestDocument } from './http-request-document'
import { HttpResponseDocument } from './http-response-document'
import type { UsageAttempt, UsageProviderExchange } from '@/shared/domain/usage'
import { UndeliveredImagePreview } from './undelivered-image-preview'
import './provider-http-exchange-document.css'

type Props = {
  stage: 'provider_request' | 'provider_response'
  exchanges: UsageProviderExchange[]
  attempts: UsageAttempt[]
  failedJob?: boolean
}

export function ProviderHTTPExchangeDocument({ stage, exchanges, attempts, failedJob = false }: Props) {
  const request = stage === 'provider_request'
  const attemptsByID = new Map(attempts.map(attempt => [attempt.id, attempt]))
  return <div className="m2-provider-http-exchanges">
    {exchanges.map((exchange, index) => {
      const attempt = attemptsByID.get(exchange.attempt_id)
      const status = exchange.response_status
      const phase = exchange.operation === 'submit' ? '提交' : exchange.operation === 'poll' ? '轮询' : exchange.operation === 'cancel' ? '取消' : '结果校对'
      const title = attempt ? `第 ${attempt.sequence} 次调用 / ${attempt.channel_name}` : `上游调用 ${index + 1}`
      return <section className="m2-provider-http-exchange" key={exchange.request_id}>
        {exchanges.length > 1 || attempt ? <div className="m2-provider-http-exchange-heading"><strong>{title}</strong><span>{phase}</span></div> : null}
        {request ? <HttpRequestDocument request={{
          method: exchange.method,
          path: exchange.path,
          contentType: exchange.request_content_type,
          headers: exchange.request_headers,
          body: exchange.request_body,
          bodyState: exchange.request_body_state,
          bodyTitle: '请求体',
        }} /> : <HttpResponseDocument statusLabel={status ? `HTTP ${status}` : '未收到响应'} response={{
          method: exchange.method,
          path: exchange.path,
          status: status ?? 0,
          headers: exchange.response_headers,
          body: exchange.response_body,
          bodyState: exchange.response_body_state,
          contentType: exchange.response_content_type,
          createdAt: exchange.created_at,
        }} jsonTitle="响应体" />}
        {!request && failedJob && exchange.operation !== 'cancel' && <UndeliveredImagePreview exchange={exchange} />}
      </section>
    })}
  </div>
}
