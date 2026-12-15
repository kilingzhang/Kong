# KongLiveActivity (iOS WidgetKit Extension)

This directory contains the iOS WidgetKit Live Activity extension rendering real-time Kong agent progress on the Lock Screen and Dynamic Island. On iOS 26 it also renders the countdown of a timer a Bot set (`KongTimerActivity.swift`), which AlarmKit requires; its Cancel button is the link `kong://alarm/cancel?id=<alarm-id>`.

## Bundle Identifier & Provisioning Profiles (Configured)

- Extension Bundle ID: `app.kong.liveactivity` (Team `SD58V5WA54`)
- App Store / TestFlight Profile: `Kong Live Activity TestFlight` (`IOS_APP_STORE`)
- Local Device Development Profile: `Kong Live Activity Development` (`IOS_APP_DEVELOPMENT`)
- Host `Info.plist` keys (configured in `mygo.json`):
  - `NSSupportsLiveActivities = true`
  - `NSSupportsLiveActivitiesFrequentUpdates = true`
- Deep links: `kong://session/<session-id>` and `kong://alarm/cancel?id=<alarm-id>` (handled by `handleOpenURL` in `devices_host.go`).

## Automated Build & Embedding

- Build the `.appex` directly for physical devices (`iphoneos`) or simulator (`iphonesimulator`):
  ```bash
  ./script/build-ios-live-activity.sh --sdk iphoneos
  ```
- `script/publish-ios-testflight.py` and `ci_scripts/build_ios_app.sh` invoke `script/build-ios-live-activity.sh` automatically before `go tool mygo build -platform ios`, embedding and signing `PlugIns/KongLiveActivity.appex` via `mygo.json`'s `ios.extensions`.
- `script/build-ios-simulator.sh` builds the simulator `.appex` into `build/ios-extensions-simulator/`, which `mygo.json` names as the extension's `simulatorPath`, then runs `go tool mygo build -platform ios/simulator`. A device-built extension keeps the simulator from installing the app.
- Regenerate `KongLiveActivity.xcodeproj` after editing `project.yml` with `xcodegen generate --spec ios/KongLiveActivity/project.yml`.
