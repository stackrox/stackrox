import { useCallback } from 'react';
import chunk from 'lodash/chunk';

import usePermissions from 'hooks/usePermissions';
import useRestQuery from 'hooks/useRestQuery';
import type {
    AdministrationEvent,
    AdministrationEventResource,
} from 'services/AdministrationEventsService';
import { fetchGlobalSearchResults } from 'services/SearchService';
import { getImages, getWatchedImages } from 'services/imageService';
import { getRequestQueryStringForSearchFilter } from 'utils/searchUtils';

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

async function searchImageIds(query: string) {
    const { results } = await fetchGlobalSearchResults({ categories: ['IMAGES'], query });
    return results;
}

async function listImageDigests(query: string) {
    // A digest can have multiple names, including watched tags on subsequent pages.
    const limit = 1000;
    const images = await getImages(query, { limit, offset: 0 });
    let count = images.length;
    while (count === limit) {
        // A full page is the only indication that another page may exist.
        // eslint-disable-next-line no-await-in-loop
        const page = await getImages(query, { limit, offset: images.length });
        images.push(...page);
        count = page.length;
    }
    return images;
}

// The search endpoint returns UUIDs. The image list returns digests in its id field.
function useWatchedIds(field: 'Image ID' | 'Image Sha', ids: string[], watchedNames?: Set<string>) {
    const identifiers = [...new Set(ids)].sort().join(',');
    const fetchIds = useCallback(async () => {
        const searchImages = field === 'Image ID' ? searchImageIds : listImageDigests;
        // Bound each GET URL even when the events page contains many distinct digests.
        const batches = chunk(identifiers.split(','), 50);
        const results = await Promise.all(
            batches.map((batch) =>
                searchImages(
                    getRequestQueryStringForSearchFilter({ [field]: batch.map((id) => `"${id}"`) })
                )
            )
        );
        return new Set(
            results
                .flat()
                .filter(({ name }) => watchedNames?.has(name))
                .map(({ id }) => id)
        );
    }, [field, identifiers, watchedNames]);
    const enabled = !!identifiers && !!watchedNames?.size;
    const { data, error } = useRestQuery(fetchIds, { enabled });
    return enabled && !error ? data : undefined;
}

export default function useWatchedEventImages(events: AdministrationEvent[]) {
    const { hasReadAccess } = usePermissions();
    const canReadWatched = hasReadAccess('WatchedImage');
    const canReadImages = hasReadAccess('Image');
    const resources = events.map(({ resource }) => resource).filter(({ type }) => type === 'Image');
    const { data, error } = useRestQuery(fetchWatchedNames, {
        enabled: canReadWatched && resources.some(({ name, id }) => name || (id && canReadImages)),
    });
    const watchedNames = canReadWatched && !error ? data : undefined;
    const unnamedIds = resources.filter(({ id, name }) => id && !name).map(({ id }) => id);
    const namesForLookup = canReadImages ? watchedNames : undefined;
    const watchedUuids = useWatchedIds(
        'Image ID',
        unnamedIds.filter((id) => !id.includes(':')),
        namesForLookup
    );
    const watchedDigests = useWatchedIds(
        'Image Sha',
        unnamedIds.filter((id) => id.includes(':')),
        namesForLookup
    );

    return ({ id, name, type }: AdministrationEventResource): boolean => {
        if (type !== 'Image' || !watchedNames?.size) {
            return false;
        }
        if (name) {
            return watchedNames.has(getWatchName(name));
        }
        return !!(watchedUuids?.has(id) || watchedDigests?.has(id));
    };
}
