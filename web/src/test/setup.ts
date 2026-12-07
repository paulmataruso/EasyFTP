// SPDX-License-Identifier: AGPL-3.0-only

import '@testing-library/jest-dom/vitest'
import { configure } from '@testing-library/react'

// Pages render through the real router and a mocked fetch; on a loaded CI box
// the default 1 s wait for findBy* is too tight and makes tests flaky.
configure({ asyncUtilTimeout: 5000 })

// jsdom does not implement the modal <dialog> API; provide a minimal version for every test.
HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
  this.setAttribute('open', '')
}
HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
  this.removeAttribute('open')
  this.dispatchEvent(new Event('close'))
}
