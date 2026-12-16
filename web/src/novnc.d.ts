declare module '@novnc/novnc' {
  export interface RFBOptions {
    credentials?: { username?: string; password?: string; target?: string }
    repeaterID?: string
    shared?: boolean
    wsProtocols?: string[]
  }

  export default class RFB {
    viewOnly: boolean
    scaleViewport: boolean
    resizeSession: boolean
    clipViewport: boolean
    focusOnClick: boolean
    background: string
    qualityLevel: number
    compressionLevel: number
    constructor(target: HTMLElement, urlOrChannel: string | WebSocket, options?: RFBOptions)
    addEventListener(type: string, listener: (event: CustomEvent<any>) => void): void
    removeEventListener(type: string, listener: (event: CustomEvent<any>) => void): void
    disconnect(): void
    sendCredentials(credentials: { username?: string; password?: string; target?: string }): void
    sendCtrlAltDel(): void
    focus(): void
    blur(): void
  }
}
