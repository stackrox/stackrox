import entityTypes from 'constants/entityTypes';
import axios from './instance';

function getBaseCveUrl(cveType) {
    if (cveType === entityTypes.NODE_CVE) {
        return '/v1/nodecves';
    }
    // VulnMgmgListCves does not render global snooze action for image CVEs.
    return '';
}

/**
 * Send request to suppress CVEs with a given IDs.
 *
 * @param {string} cveType The type of CVEs to suppress
 * @param {string[]} cveNames CVE names to suppress
 * @param {string} duration CVE suppress duration, in seconds followed by "s" (e.g. "86400s"), or "0s" for an indefinite snooze
 * @returns {Promise<AxiosResponse, Error>} fulfilled in case of success or rejected with an error
 */
export function suppressVulns(cveType, cveNames, duration = '0s') {
    const baseUrl = getBaseCveUrl(cveType);
    return baseUrl
        ? axios
              .patch(`${baseUrl}/suppress`, { cves: cveNames, duration })
              .then((response) => response.data)
        : Promise.resolve({});
}

/**
 * Send request to unsuppress CVEs with a given IDs.
 *
 * @param {string} cveType The type of CVEs to suppress
 * @param {string[]} cveNames CVE names to suppress
 * @returns {Promise<AxiosResponse, Error>} fulfilled in case of success or rejected with an error
 */
export function unsuppressVulns(cveType, cveNames) {
    const baseUrl = getBaseCveUrl(cveType);
    return baseUrl
        ? axios.patch(`${baseUrl}/unsuppress`, { cves: cveNames }).then((response) => response.data)
        : Promise.resolve({});
}
