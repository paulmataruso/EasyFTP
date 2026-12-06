export interface Meta {
  version: string
  tls_mode: 'acme' | 'selfsigned' | 'http' | 'external' | string
  insecure_transport: boolean
}

export interface LoginRequest {
  username: string
  password: string
}
