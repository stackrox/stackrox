import { resolveDbHealthStatus } from './ScannerPanel';
import { healthStatusLabels } from '../../cluster.constants';

describe(Cypress.spec.relative, () => {
    describe('resolveDbHealthStatus', () => {
        it('returns n/a when desiredPods is undefined or 0', () => {
            expect(resolveDbHealthStatus(undefined, 1, null)).to.equal('n/a');
            expect(resolveDbHealthStatus(0, 1, null)).to.equal('n/a');
        });

        it('returns UNHEALTHY when no pods are ready', () => {
            expect(resolveDbHealthStatus(1, 0, null)).to.equal(healthStatusLabels.UNHEALTHY);
            expect(resolveDbHealthStatus(1, undefined, null)).to.equal(
                healthStatusLabels.UNHEALTHY
            );
        });

        it('returns UNHEALTHY when database mode is MODE_INVALID', () => {
            expect(
                resolveDbHealthStatus(1, 1, {
                    mode: 'MODE_INVALID',
                    runningPostgresVersion: '',
                    expectedPostgresVersion: '',
                    lastUpdated: null,
                })
            ).to.equal(healthStatusLabels.UNHEALTHY);
        });

        it('returns DEGRADED when database mode is MODE_FALLBACK', () => {
            expect(
                resolveDbHealthStatus(1, 1, {
                    mode: 'MODE_FALLBACK',
                    runningPostgresVersion: '15.17',
                    expectedPostgresVersion: '16',
                    lastUpdated: '2026-12-16T12:00:00Z',
                })
            ).to.equal(healthStatusLabels.DEGRADED);
        });

        it('returns HEALTHY when database mode is MODE_NORMAL', () => {
            expect(
                resolveDbHealthStatus(1, 1, {
                    mode: 'MODE_NORMAL',
                    runningPostgresVersion: '16.15',
                    expectedPostgresVersion: '16',
                    lastUpdated: '2026-12-16T12:00:00Z',
                })
            ).to.equal(healthStatusLabels.HEALTHY);
        });

        it('returns HEALTHY when database status is null', () => {
            expect(resolveDbHealthStatus(1, 1, null)).to.equal(healthStatusLabels.HEALTHY);
        });

        it('returns HEALTHY when database status is undefined', () => {
            expect(resolveDbHealthStatus(1, 1, undefined)).to.equal(healthStatusLabels.HEALTHY);
        });
    });
});
