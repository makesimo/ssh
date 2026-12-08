import type { InjectionKey, Ref } from 'vue'
import type { Action, Value } from './core'

export interface GenUIRuntime {
  setValue(name: string, value: Value): void
  runActions(actions: readonly Action[]): Promise<void>
  send(text: string): void
  fillTerminal(command: string): void
  copy(text: string): void
  disabled: Ref<boolean>
}

export const genUIRuntimeKey: InjectionKey<GenUIRuntime> = Symbol('ssh-gateway-genui-runtime')
