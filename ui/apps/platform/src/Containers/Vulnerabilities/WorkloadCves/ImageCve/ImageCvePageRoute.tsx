import { hideColumnIf } from 'hooks/useManagedColumns';
import useFeatureFlags from 'hooks/useFeatureFlags';
import useIsScannerV4Enabled from 'hooks/useIsScannerV4Enabled';
import { getSearchFilterConfigWithFeatureFlagDependency } from 'Components/CompoundSearchFilter/utils/utils';

import {
    clusterSearchFilterConfig,
    deploymentSearchFilterConfig,
    imageComponentSearchFilterConfig,
    imageSearchFilterConfig,
    namespaceSearchFilterConfig,
} from '../../searchFilterConfig';
import ImageCvePage from './ImageCvePage';
import useWorkloadCveViewContext from '../hooks/useWorkloadCveViewContext';
import useVulnerabilityState from '../hooks/useVulnerabilityState';

function ImageCvePageRoute() {
    const { isFeatureFlagEnabled } = useFeatureFlags();

    const { overviewEntityTabs } = useWorkloadCveViewContext();
    const searchFilterConfig = getSearchFilterConfigWithFeatureFlagDependency(
        isFeatureFlagEnabled,
        overviewEntityTabs.includes('Deployment')
            ? [
                  clusterSearchFilterConfig,
                  deploymentSearchFilterConfig,
                  imageSearchFilterConfig,
                  imageComponentSearchFilterConfig,
                  namespaceSearchFilterConfig,
              ]
            : [imageSearchFilterConfig, imageComponentSearchFilterConfig]
    );

    const vulnerabilityState = useVulnerabilityState();
    const isScannerV4Enabled = useIsScannerV4Enabled();

    const imageTableColumnOverrides = {
        nvdCvss: hideColumnIf(!isScannerV4Enabled),
    };
    const deploymentTableColumnOverrides = {};

    return (
        <ImageCvePage
            searchFilterConfig={searchFilterConfig}
            showVulnerabilityStateTabs
            vulnerabilityState={vulnerabilityState}
            imageTableColumnOverrides={imageTableColumnOverrides}
            deploymentTableColumnOverrides={deploymentTableColumnOverrides}
        />
    );
}

export default ImageCvePageRoute;
