import { gql, useQuery } from '@apollo/client';

import type { WatchStatus } from 'Containers/Vulnerabilities/types';
import usePermissions from 'hooks/usePermissions';
import useRestQuery from 'hooks/useRestQuery';
import type {
    AdministrationEvent,
    AdministrationEventResource,
} from 'services/AdministrationEventsService';
import { getWatchedImages } from 'services/imageService';
import { getRequestQueryStringForSearchFilter } from 'utils/searchUtils';

type ImageStatus = { identifier: string; watchStatus: WatchStatus };

const watchStatusQuery = gql`
    query administrationEventImageWatchStatus(
        $ids: String!
        $digests: String!
        $hasIds: Boolean!
        $hasDigests: Boolean!
    ) {
        byId: imageV2s(query: $ids) @include(if: $hasIds) {
            identifier: id
            watchStatus
        }
        byDigest: images(query: $digests) @include(if: $hasDigests) {
            identifier: digest
            watchStatus
        }
    }
`;

async function fetchWatchedNames() {
    const images = await getWatchedImages();
    return new Set(images.map(({ name }) => name));
}

// Events can contain the reference as entered. Watches use a fully qualified repository and tag.
function getWatchName(reference: string): string {
    const [name, digest] = reference.split('@');
    const parts = name.split('/');
    const first = parts[0];
    const hasRegistry = parts.length > 1 && (first === 'localhost' || /[.:A-Z]/.test(first));
    const registry = hasRegistry ? parts.shift() : 'docker.io';
    const isDockerHub = registry === 'docker.io' || registry === 'index.docker.io';
    if (isDockerHub && parts.length === 1) {
        parts.unshift('library');
    }

    const fullName = `${isDockerHub ? 'docker.io' : registry}/${parts.join('/')}`;
    return !digest && !parts[parts.length - 1].includes(':') ? `${fullName}:latest` : fullName;
}

export default function useWatchedEventImages(events: AdministrationEvent[]) {
    const { hasReadAccess } = usePermissions();
    const canReadWatched = hasReadAccess('WatchedImage');
    const resources = events.map(({ resource }) => resource).filter(({ type }) => type === 'Image');
    const { data: names, error: namesError } = useRestQuery(fetchWatchedNames, {
        enabled: canReadWatched && resources.some(({ name }) => name),
    });

    // Watches are keyed by name. Some failures record only the image UUID or legacy digest.
    const ids = new Set<string>();
    const digests = new Set<string>();
    resources.forEach(({ id, name }) => {
        if (id && !name) {
            const identifiers = id.includes(':') ? digests : ids;
            identifiers.add(`"${id}"`);
        }
    });
    const canReadStatuses = canReadWatched && hasReadAccess('Image');
    const { data } = useQuery<{
        byId?: ImageStatus[];
        byDigest?: ImageStatus[];
    }>(watchStatusQuery, {
        skip: !canReadStatuses || (ids.size === 0 && digests.size === 0),
        variables: {
            ids: getRequestQueryStringForSearchFilter({ 'Image ID': [...ids] }),
            digests: getRequestQueryStringForSearchFilter({ 'Image Sha': [...digests] }),
            hasIds: ids.size > 0,
            hasDigests: digests.size > 0,
        },
        fetchPolicy: 'network-only',
    });

    const watchedIds = new Set(
        [...(data?.byId ?? []), ...(data?.byDigest ?? [])]
            .filter(({ watchStatus }) => watchStatus === 'WATCHED')
            .map(({ identifier }) => identifier)
    );

    return ({ id, name, type }: AdministrationEventResource): boolean => {
        if (type !== 'Image' || !canReadWatched) {
            return false;
        }
        if (name) {
            return !namesError && !!names?.has(getWatchName(name));
        }
        return canReadStatuses && watchedIds.has(id);
    };
}
