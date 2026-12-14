Unicode true
!include "MUI2.nsh"

!define APPNAME "M87 Control"
!define EXENAME "M87Control.exe"
!define VERSION "1.2.2"
!define UNINSTKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\M87Control"
!define RUNKEY "Software\Microsoft\Windows\CurrentVersion\Run"

Name "${APPNAME}"
OutFile "M87-Control-Setup.exe"
InstallDir "$LOCALAPPDATA\Programs\${APPNAME}"
InstallDirRegKey HKCU "${UNINSTKEY}" "InstallLocation"
RequestExecutionLevel user
SetCompressor /SOLID lzma
BrandingText "${APPNAME} ${VERSION}"

VIProductVersion "1.2.2.0"
VIAddVersionKey /LANG=1036 "ProductName" "${APPNAME}"
VIAddVersionKey /LANG=1036 "FileDescription" "Installation de ${APPNAME}"
VIAddVersionKey /LANG=1036 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=1036 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=1036 "LegalCopyright" "Axel"

!define MUI_ICON "res\app.ico"
!define MUI_UNICON "res\app.ico"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC
!define MUI_WELCOMEPAGE_TEXT "Cet assistant va installer ${APPNAME}, pour régler l'horloge, l'éclairage et les options de ton clavier RK M87.$\r$\n$\r$\nS'il est installé, l'ancien « RK Clock Sync » sera retiré.$\r$\n$\r$\nAucun droit administrateur n'est nécessaire.$\r$\n$\r$\nFerme le logiciel RK officiel avant d'utiliser ${APPNAME}."
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXENAME}"
!define MUI_FINISHPAGE_RUN_TEXT "Lancer ${APPNAME}"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "French"

Function StopApp
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${EXENAME}'
  Pop $0
  Sleep 400
FunctionEnd

Function un.StopApp
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${EXENAME}'
  Pop $0
  Sleep 400
FunctionEnd

Section "${APPNAME} (requis)" SecMain
  SectionIn RO
  Call StopApp
  ; --- retrait de l'ancienne version « RK Clock Sync » ---
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM RKClockSync.exe'
  Pop $0
  DeleteRegValue HKCU "${RUNKEY}" "RK Clock Sync"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\RKClockSync"
  Delete "$SMPROGRAMS\RK Clock Sync.lnk"
  Delete "$DESKTOP\RK Clock Sync.lnk"
  Delete "$LOCALAPPDATA\Programs\RK Clock Sync\RKClockSync.exe"
  Delete "$LOCALAPPDATA\Programs\RK Clock Sync\Desinstaller.exe"
  RMDir "$LOCALAPPDATA\Programs\RK Clock Sync"
  RMDir /r "$APPDATA\RK Clock Sync"
  SetOutPath "$INSTDIR"
  File "${EXENAME}"
  WriteUninstaller "$INSTDIR\Desinstaller.exe"
  CreateShortcut "$SMPROGRAMS\${APPNAME}.lnk" "$INSTDIR\${EXENAME}"

  WriteRegStr HKCU "${UNINSTKEY}" "DisplayName" "${APPNAME}"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTKEY}" "Publisher" "Axel"
  WriteRegStr HKCU "${UNINSTKEY}" "DisplayIcon" "$INSTDIR\${EXENAME}"
  WriteRegStr HKCU "${UNINSTKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTKEY}" "UninstallString" '"$INSTDIR\Desinstaller.exe"'
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTKEY}" "NoRepair" 1
  WriteRegDWORD HKCU "${UNINSTKEY}" "EstimatedSize" 6000
SectionEnd

Section "Lancer au démarrage de Windows" SecAutostart
  WriteRegStr HKCU "${RUNKEY}" "${APPNAME}" '"$INSTDIR\${EXENAME}" --tray'
SectionEnd

Section /o "Raccourci sur le Bureau" SecDesktop
  CreateShortcut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXENAME}"
SectionEnd

Section "Uninstall"
  Call un.StopApp
  DeleteRegValue HKCU "${RUNKEY}" "${APPNAME}"
  DeleteRegKey HKCU "${UNINSTKEY}"
  Delete "$SMPROGRAMS\${APPNAME}.lnk"
  Delete "$DESKTOP\${APPNAME}.lnk"
  Delete "$INSTDIR\${EXENAME}"
  Delete "$INSTDIR\Desinstaller.exe"
  RMDir "$INSTDIR"
  RMDir /r "$APPDATA\${APPNAME}"
SectionEnd
