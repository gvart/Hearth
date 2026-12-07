// The Connect platform wizard's model. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  categoryOf,
  channelNameError,
  connectChoices,
  connectHash,
  filterChoices,
  groupChoices,
  hashOfURL,
  parseConnectHash,
  returnTarget,
  suggestChannelName,
  withChannel,
} from '../src/connect.ts';

const entry = (name, extra = {}) => ({ name, version: '1', tier: 'official', description: `${name} plugin`, ...extra });

const available = [entry('kubernetes', { label: 'Kubernetes' }), entry('ntfy'), entry('telegram'), entry('pihole', { label: 'Pi-hole' }), entry('hello', { example: true }), entry('openai')];

test('choices are grouped as Infrastructure, Network, Notifications and AI, examples left out', () => {
  const choices = connectChoices(available, [], []);
  assert.deepEqual(
    groupChoices(choices).map((g) => [g.label, g.choices.map((c) => c.name)]),
    [
      ['Infrastructure', ['kubernetes']],
      ['Network', ['pihole']],
      ['Notifications', ['ntfy', 'telegram']],
      ['AI', ['openai']],
    ],
  );
});

test('notify mode offers only the notifiers, installed or not', () => {
  const choices = connectChoices(available, [entry('ntfy')], [], { purpose: 'notify' });
  assert.deepEqual(choices.map((c) => [c.name, c.installed]), [['ntfy', true], ['telegram', false]]);
  // An installed plugin of kind notifier that the catalog does not list joins them.
  const views = [{ name: 'gotify', kinds: ['notifier'] }];
  const more = connectChoices(available, [entry('gotify')], views, { purpose: 'notify' });
  assert.deepEqual(more.map((c) => c.name), ['gotify', 'ntfy', 'telegram']);
  assert.equal(categoryOf('gotify', ['notifier']), 'notifications');
  assert.equal(categoryOf('mystery'), 'other');
});

test('search matches the label, the description and the category', () => {
  const choices = connectChoices(available, [], []);
  assert.deepEqual(filterChoices(choices, 'pi-hole').map((c) => c.name), ['pihole']);
  assert.deepEqual(filterChoices(choices, 'network').map((c) => c.name), ['pihole']);
  assert.deepEqual(filterChoices(choices, 'zzz'), []);
  assert.equal(filterChoices(choices, '  ').length, choices.length);
});

test('the route reads ?category=notify and a safe return, from both spellings', () => {
  assert.deepEqual(parseConnectHash('#/integrations/connect'), {});
  assert.deepEqual(parseConnectHash('#/platforms/connect?category=notify'), { purpose: 'notify' });
  assert.deepEqual(parseConnectHash('#/integrations/connect?category=notify&return=%23%2Fautomations'), {
    purpose: 'notify',
    back: '#/automations',
  });
  // Only a page of this app: never another site, never the wizard itself.
  assert.deepEqual(parseConnectHash('#/integrations/connect?return=https%3A%2F%2Fevil.example'), {});
  assert.deepEqual(parseConnectHash('#/integrations/connect?return=%23%2Fintegrations%2Fconnect'), {});
  for (const bad of ['%2F%2Fevil.example', '%23%2F%2Fevil.example', 'javascript%3Aalert(1)', '%23evil', '']) {
    assert.deepEqual(parseConnectHash(`#/integrations/connect?category=notify&return=${bad}`), { purpose: 'notify' }, bad);
  }
  assert.equal(parseConnectHash('#/integrations'), undefined);
  assert.equal(connectHash({ purpose: 'notify', back: '#/automations' }), '#/integrations/connect?category=notify&return=%23%2Fautomations');
  assert.equal(connectHash(), '#/integrations/connect');
});

test('the wizard returns to the link’s page, else where the user came from, else Platforms', () => {
  assert.equal(returnTarget({ back: '#/automations' }, '#/devices', '#/integrations'), '#/automations');
  assert.equal(returnTarget({}, '#/notifications', '#/integrations'), '#/notifications');
  assert.equal(returnTarget({}, '#/integrations/connect', '#/integrations'), '#/integrations');
  assert.equal(returnTarget(undefined, undefined, '#/integrations'), '#/integrations');
  assert.equal(hashOfURL('https://hub.lan:8443/#/devices'), '#/devices');
  assert.equal(hashOfURL('https://hub.lan:8443/'), '');
});

test('the return hash carries the new channel', () => {
  assert.equal(withChannel('#/automations/new', 'phone'), '#/automations/new?channel=phone');
  assert.equal(withChannel('#/automations/new?x=1', 'a b'), '#/automations/new?x=1&channel=a+b');
  assert.equal(withChannel('#/automations/new?channel=old&x=1', 'new'), '#/automations/new?channel=new&x=1');
});

test('a channel name follows the hub’s rule and is not one already taken', () => {
  assert.equal(channelNameError('phone', []), undefined);
  assert.match(channelNameError('', []), /name/);
  assert.match(channelNameError('My Phone', []), /lowercase/);
  assert.match(channelNameError('phone', ['phone']), /exists/);
  assert.equal(suggestChannelName('ntfy', 'default', []), 'ntfy-alerts');
  assert.equal(suggestChannelName('ntfy', 'Home', ['ntfy-home']), 'ntfy-home-2');
});
