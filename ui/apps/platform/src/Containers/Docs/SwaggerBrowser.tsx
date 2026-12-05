import { useEffect, useState } from 'react';
import SwaggerUI from 'swagger-ui-react';
import 'swagger-ui-react/swagger-ui.css';
import Raven from 'raven-js';
import type { AxiosResponse } from 'axios';

import LoadingSection from 'Components/PatternFly/LoadingSection';
import axios from 'services/instance';

import './SwaggerBrowser.css';

// See useTheme hook for dark-mode class

// https://github.com/swagger-api/swagger-ui/blob/main/docs/usage/configuration.md#display

// The default expansion depth for models
// (set to -1 completely hide the models).
const defaultModelsExpandDepth = -1;

// Controls the default expansion setting for the operations and tags.
// 'none' (expands nothing
const docExpansion = 'none';

// The top bar will show an edit box that you can use to filter the tagged operations that are shown.
// Can be Boolean to enable or disable.
const filter = true;

// Set to false to deactivate syntax highlighting of payloads and cURL command.
// Highlight.js syntax coloring theme to use. (Only these 7 styles are available.)
const syntaxHighlight = false;

// https://github.com/swagger-api/swagger-ui/blob/main/docs/usage/configuration.md#network

// By default, Swagger UI attempts to validate specs against swagger.io's online validator.
// Setting it to either none, 127.0.0.1 or localhost will disable validation.
const validatorUrl = 'none';

export type SwaggerBrowserProps = {
    uri: string;
};

function SwaggerBrowser({ uri }: SwaggerBrowserProps) {
    const [result, setResult] = useState<AxiosResponse | null>(null);
    const [loading, setLoading] = useState(true);
    const [isError, setIsError] = useState(false);

    useEffect(() => {
        axios(uri)
            .then((fetchResult) => {
                setResult(fetchResult);
            })
            .catch((e) => {
                Raven.captureException(e);
                setIsError(true);
            })
            .finally(() => {
                setLoading(false);
            });
    }, [uri]);

    if (isError) {
        return <div>Unable to load API data.</div>;
    }
    if (loading) {
        return <LoadingSection variant="dark" />;
    }
    if (result?.data) {
        return (
            <SwaggerUI
                spec={result.data}
                defaultModelsExpandDepth={defaultModelsExpandDepth}
                docExpansion={docExpansion}
                filter={filter}
                syntaxHighlight={syntaxHighlight}
                validatorUrl={validatorUrl}
            />
        );
    }
}

export default SwaggerBrowser;
