import { getImagePlatformLabel } from './BaseImageAssessmentCard.utils';

describe('getImagePlatformLabel', () => {
    it('returns os/architecture/variant when variant is present', () => {
        expect(getImagePlatformLabel({ os: 'linux', architecture: 'arm', variant: 'v7' })).toBe(
            'linux/arm/v7'
        );
    });

    it('returns os/architecture when variant is empty', () => {
        expect(getImagePlatformLabel({ os: 'linux', architecture: 'amd64', variant: '' })).toBe(
            'linux/amd64'
        );
    });
});
