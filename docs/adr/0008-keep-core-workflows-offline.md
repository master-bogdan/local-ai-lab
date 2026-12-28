# Keep inference local and core workflows available offline

An installed Lab must support local chat, coding, workspace knowledge and management without internet access or a required account. A local endpoint can still route requests to a cloud model, so Lab sessions must use local models and report failures without switching to a hosted provider.

In v1, expose Lab services on loopback only and send no Lab telemetry or automatic crash reports. Give users separate controls for update checks, model downloads and web search. Offline mode overrides all three and blocks any other external request initiated by the Lab.

Post-install checks must respect offline mode. If a required model is missing, explain what is missing without starting a download. Disclose third-party client requirements separately because the Lab's network controls cover its own requests.
