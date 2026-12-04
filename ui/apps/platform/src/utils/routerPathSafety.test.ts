import { createRequire } from 'node:module';

import { resolvePath } from 'react-router-dom-v5-compat';

import { getEntityPath } from 'Containers/AccessControl/accessControlPaths';

import parseURL from './URLParser';
import { safeGeneratePath } from './urlUtils';

/**
 * CVE-2026-139998 / GHSA-x8j4-g9rr-8j87 is a ReDoS in `matchPathImpl`
 * (node_modules/@remix-run/router/dist/router.cjs.js:1046,1057) which degrades superlinearly once
 * the pathname handed to it contains a long run of `/` characters.
 *
 * Decoded URL parameters can contain `/` in the app, so these tests cover the URL builders that
 * turn such a value into a pathname, i.e. that a run is never produced in the first place.
 */
describe('URL paths built from params that contain slashes', () => {
    const decodedId = `${'/'.repeat(3)}x`;

    it('pins react-router v6, the version this analysis applies to', () => {
        // ROX-40093 / CVE-2026-139998: the reasoning in this file depends on v6 behavior, i.e.
        // resolvePath collapsing slash runs and decodePath re-escaping decoded slashes, both of
        // which the v6 matcher (@remix-run/router) receives instead of a slash run.
        // v7 dropped the compat layer and replaced the matcher with a linear scan (7.18.3+), so
        // this test and the encoding workarounds below are obsolete once we update to v7:
        // delete them together with this assertion when the compat migration lands and this test begins to fail
        const appRequire = createRequire(import.meta.url);
        const compatRequire = createRequire(appRequire.resolve('react-router-dom-v5-compat'));

        expect(compatRequire('react-router/package.json').version as string).toMatch(/^6\./);
    });

    it('re-encodes ids when generating a path from workflow state', () => {
        const pathname = `/main/vulnerability-management/image/${encodeURIComponent(decodedId)}`;

        const state = parseURL({ pathname, search: '' });

        // parseURL decodes the param into app state, so the slash run is present in the model.
        expect(
            state.stateStack.some((item: { entityId?: string }) => item.entityId === decodedId)
        ).toBe(true);
        // generateURL encodes each param before generatePath, so it never reaches a pathname.
        expect(state.toUrl()).toBe('/main/vulnerability-management/image/%2F%2F%2Fx');
    });

    it('encodes ids when generating an access control path', () => {
        expect(getEntityPath('ROLE', decodedId)).toBe('/main/access-control/roles/%2F%2F%2Fx');
    });

    it('encodes values when generating a path with safeGeneratePath', () => {
        expect(
            safeGeneratePath(
                '/main/compliance/coverage/profiles/:profileName/checks',
                { profileName: decodedId },
                '/main'
            )
        ).toBe('/main/compliance/coverage/profiles/%2F%2F%2Fx/checks');
    });

    it('collapses a slash run that reaches the navigation boundary', () => {
        // Last line of defense: navigation normalizes literal runs before the location is
        // updated, i.e. before the pathname is matched against the routes.
        expect(resolvePath(`/main/access-control/roles${decodedId}`).pathname).toBe(
            '/main/access-control/roles/x'
        );
    });
});
