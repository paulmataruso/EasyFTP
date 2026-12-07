// SPDX-License-Identifier: AGPL-3.0-only

import {
  forwardRef,
  useEffect,
  useId,
  useRef,
  useState,
  type HTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
} from 'react'
import { Icon } from '../Icon'
import { cx } from './cx'
import { IconButton } from './Button'

export function HelpText({ id, children }: { id?: string; children: ReactNode }) {
  return (
    <span id={id} className="help">
      {children}
    </span>
  )
}

/** Inline validation message. Linked to its control with aria-describedby by the field components. */
export function FieldError({ id, children }: { id?: string; children: ReactNode }) {
  return (
    <span id={id} className="error-text">
      <Icon name="circle-alert" size="sm" />
      {children}
    </span>
  )
}

interface FieldChrome {
  label: string
  help?: ReactNode
  error?: ReactNode
}

function useFieldIds(idProp: string | undefined, help: ReactNode, error: ReactNode) {
  const generated = useId()
  const id = idProp ?? generated
  const helpId = help ? `${id}-help` : undefined
  const errorId = error ? `${id}-error` : undefined
  const describedBy = [errorId, helpId].filter(Boolean).join(' ') || undefined
  return { id, helpId, errorId, describedBy }
}

export interface TextFieldProps extends InputHTMLAttributes<HTMLInputElement>, FieldChrome {
  small?: boolean
}

export const TextField = forwardRef<HTMLInputElement, TextFieldProps>(function TextField(
  { label, help, error, small, id: idProp, className, ...rest },
  ref,
) {
  const { id, helpId, errorId, describedBy } = useFieldIds(idProp, help, error)
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <input
        ref={ref}
        id={id}
        className={cx('input', small && 'input--sm', !!error && 'is-invalid', className)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        {...rest}
      />
      {error && <FieldError id={errorId}>{error}</FieldError>}
      {help && <HelpText id={helpId}>{help}</HelpText>}
    </div>
  )
})

export type PasswordFieldProps = Omit<TextFieldProps, 'type' | 'small'>

/** Password input with a show/hide toggle. The toggle is a real button and keeps focus order sensible. */
export const PasswordField = forwardRef<HTMLInputElement, PasswordFieldProps>(function PasswordField(
  { label, help, error, id: idProp, className, ...rest },
  ref,
) {
  const [shown, setShown] = useState(false)
  const { id, helpId, errorId, describedBy } = useFieldIds(idProp, help, error)
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <div className="input-wrap">
        <input
          ref={ref}
          id={id}
          type={shown ? 'text' : 'password'}
          className={cx('input', !!error && 'is-invalid', className)}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          {...rest}
        />
        <IconButton
          icon={shown ? 'eye-off' : 'eye'}
          size="sm"
          className="input-wrap__btn"
          aria-label={shown ? 'Hide password' : 'Show password'}
          aria-pressed={shown}
          onClick={() => setShown((s) => !s)}
        />
      </div>
      {error && <FieldError id={errorId}>{error}</FieldError>}
      {help && <HelpText id={helpId}>{help}</HelpText>}
    </div>
  )
})

export interface SelectProps extends SelectHTMLAttributes<HTMLSelectElement>, FieldChrome {
  small?: boolean
}

export const Select = forwardRef<HTMLSelectElement, SelectProps>(function Select(
  { label, help, error, small, id: idProp, className, children, ...rest },
  ref,
) {
  const { id, helpId, errorId, describedBy } = useFieldIds(idProp, help, error)
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <select
        ref={ref}
        id={id}
        className={cx('select', small && 'select--sm', !!error && 'is-invalid', className)}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        {...rest}
      >
        {children}
      </select>
      {error && <FieldError id={errorId}>{error}</FieldError>}
      {help && <HelpText id={helpId}>{help}</HelpText>}
    </div>
  )
})

export interface CheckboxProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'type'> {
  /** Visible label. Without it, pass aria-label. */
  label?: ReactNode
  /** Mixed state, for select-all. */
  indeterminate?: boolean
}

export const Checkbox = forwardRef<HTMLInputElement, CheckboxProps>(function Checkbox(
  { label, indeterminate, className, ...rest },
  ref,
) {
  const inner = useRef<HTMLInputElement | null>(null)
  useEffect(() => {
    if (inner.current) inner.current.indeterminate = !!indeterminate
  }, [indeterminate])
  const input = (
    <input
      {...rest}
      type="checkbox"
      className={cx('check', indeterminate && 'is-mixed', className)}
      aria-checked={indeterminate ? 'mixed' : undefined}
      ref={(el) => {
        inner.current = el
        if (typeof ref === 'function') ref(el)
        else if (ref) ref.current = el
      }}
    />
  )
  return label ? (
    <label className="inline">
      {input}
      {label}
    </label>
  ) : (
    input
  )
})

export interface RadioProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'type'> {
  label?: ReactNode
}

export const Radio = forwardRef<HTMLInputElement, RadioProps>(function Radio({ label, className, ...rest }, ref) {
  const input = <input ref={ref} {...rest} type="radio" className={cx('radio', className)} />
  return label ? (
    <label className="inline">
      {input}
      {label}
    </label>
  ) : (
    input
  )
})

export interface RadioCardProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'type' | 'title'> {
  title: ReactNode
  description?: ReactNode
  /** Badge or other node beside the title. */
  badge?: ReactNode
  /** Danger note shown under the description. */
  danger?: boolean
}

/** A controlled radio card: pass `checked`. */
export const RadioCard = forwardRef<HTMLInputElement, RadioCardProps>(function RadioCard(
  { title, description, badge, danger, checked, className, ...rest },
  ref,
) {
  return (
    <label className={cx('radio-card', checked && 'is-on', danger && 'is-danger', className)}>
      <input ref={ref} {...rest} checked={checked} type="radio" className="radio" />
      <span className="body">
        <span className="title">
          {title}
          {badge}
        </span>
        {description && <span className="desc">{description}</span>}
      </span>
    </label>
  )
})

export interface SwitchProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'type' | 'role'> {
  /** Visible label. Without it, pass aria-label. */
  label?: ReactNode
}

export const Switch = forwardRef<HTMLInputElement, SwitchProps>(function Switch({ label, className, ...rest }, ref) {
  const input = <input ref={ref} {...rest} type="checkbox" role="switch" className={cx('switch', className)} />
  return label ? (
    <label className="inline">
      {input}
      {label}
    </label>
  ) : (
    input
  )
})

export interface FormRowProps extends Omit<HTMLAttributes<HTMLDivElement>, 'children'> {
  label: string
  help?: ReactNode
  /** Id of the control the label belongs to. */
  htmlFor?: string
  locked?: boolean
  /** The control(s) on the right. */
  children: ReactNode
  wide?: boolean
  /** Validation message shown under the control. */
  error?: ReactNode
}

/** A setting with an explanation on the left and its control on the right. */
export function FormRow({ label, help, htmlFor, locked, children, wide, error, className, ...rest }: FormRowProps) {
  const helpId = useId()
  return (
    <div className={cx('form-row', locked && 'form-row--locked', className)} {...rest}>
      <div className="form-row__text">
        <label className="label" htmlFor={htmlFor}>
          {label}
        </label>
        {help && <HelpText id={helpId}>{help}</HelpText>}
      </div>
      <div className={cx('form-row__control', (wide || !!error) && 'form-row__control--wide')}>
        {children}
        {error && <FieldError>{error}</FieldError>}
      </div>
    </div>
  )
}
