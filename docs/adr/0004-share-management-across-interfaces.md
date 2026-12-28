# Share one management engine across the terminal and desktop

The terminal installer ships first. By v1.0 a single Lab desktop app will offer graphical setup and an ongoing management dashboard. Both interfaces will use the same catalog, inventory and rules for planning and applying changes, so switching interfaces preserves ownership and installed state.

This requires separating prompts and presentation from installation logic early. It avoids two installers making different decisions about the same software, particularly when a personal installation and a Lab-managed copy coexist.
