// The link to the notification wizard and the channel it hands back. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { channelFromHash, setUpChannelHref } from '../src/automations/channelreturn.ts';

test('the wizard link carries the page to come back to', () => {
  assert.equal(
    setUpChannelHref('#/automations/edit/offline'),
    '#/integrations/connect?category=notify&return=%23%2Fautomations%2Fedit%2Foffline',
  );
});

test('the channel is read from the returned address', () => {
  assert.equal(channelFromHash('#/automations/edit/offline?channel=phone'), 'phone');
  assert.equal(channelFromHash('#/automations/edit/offline'), '');
  assert.equal(channelFromHash('#/automations/new?x=1'), '');
});
