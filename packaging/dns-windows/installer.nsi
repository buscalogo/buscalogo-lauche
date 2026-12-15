; Instalador do BuscaLogo DNS para Windows (cliente leve: só usar a rede).
; Gerado por scripts/package-dns-windows.sh — não rode direto.
Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
!include "WinVer.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

!define PRODUCT "BuscaLogo DNS"
!define EXE "buscalogo-dns.exe"
!define SERVICE "BuscaLogoDNS"
!define ARP "Software\Microsoft\Windows\CurrentVersion\Uninstall\BuscaLogoDNS"
!define RUNKEY "Software\Microsoft\Windows\CurrentVersion\Run"

Var FinishText
; "1" quando quem chama é a atualização automática (/ATUALIZAR).
Var Updating

Name "${PRODUCT}"
OutFile "${OUTFILE}"
; Pasta fixa: o serviço roda como SYSTEM, então o programa precisa ficar onde só
; administrador grava, e o diretório de dados é escolhido a partir deste nome.
InstallDir "$PROGRAMFILES64\BuscaLogo DNS"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
SetCompressorDictSize 32
ShowInstDetails nevershow
ShowUninstDetails nevershow
BrandingText "BuscaLogo DNS ${VERSION}"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=1046 "ProductName" "${PRODUCT}"
VIAddVersionKey /LANG=1046 "CompanyName" "BuscaLogo"
VIAddVersionKey /LANG=1046 "FileDescription" "Instalador do BuscaLogo DNS"
VIAddVersionKey /LANG=1046 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=1046 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=1046 "LegalCopyright" "BuscaLogo"

!define MUI_ICON "app.ico"
!define MUI_UNICON "app.ico"
!define MUI_ABORTWARNING
!define MUI_WELCOMEPAGE_TITLE "Instalar o BuscaLogo DNS"
!define MUI_WELCOMEPAGE_TEXT "Com ele, este computador abre os sites da rede BuscaLogo (os que terminam em .bl e .lo).$\r$\n$\r$\nVocê não precisa configurar nada: é só clicar em Instalar e esperar menos de um minuto.$\r$\n$\r$\nO resto da sua internet continua igual. Para os sites abrirem sem aviso de segurança, o instalador adiciona o certificado da rede BuscaLogo ao Windows. Se você desinstalar, tudo volta a ser como era."
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_TITLE "BuscaLogo DNS instalado"
!define MUI_FINISHPAGE_TEXT "$FinishText"
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Abrir https://buscalogo.bl agora"
!define MUI_FINISHPAGE_RUN_FUNCTION OpenHome
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "PortugueseBR"

Function .onInit
  StrCpy $Updating "0"
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "/ATUALIZAR" $1
  ${IfNot} ${Errors}
    StrCpy $Updating "1"
  ${EndIf}
  ${IfNot} ${RunningX64}
  ${OrIfNot} ${AtLeastWin10}
    MessageBox MB_ICONSTOP "O BuscaLogo DNS precisa do Windows 10 ou 11 de 64 bits." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
  ; O Agent completo já faz tudo isto e usa as mesmas portas.
  ReadRegStr $0 HKLM "SYSTEM\CurrentControlSet\Services\BuscaLogoAgent" "ImagePath"
  ${If} $0 != ""
    MessageBox MB_ICONSTOP "O BuscaLogo Agent (cliente completo) já está instalado e já abre os sites .bl e .lo.$\r$\n$\r$\nPara usar a versão leve, desinstale o Agent primeiro." /SD IDOK
    SetErrorLevel 3
    Quit
  ${EndIf}
FunctionEnd

; Abre pelo Explorer, que roda como o usuário: nada do instalador herda administrador.
Function OpenHome
  Exec '"$WINDIR\explorer.exe" "https://buscalogo.bl/"'
FunctionEnd

!macro StopRunning
  nsExec::Exec '"$SYSDIR\net.exe" stop ${SERVICE}'
  Pop $0
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${EXE}'
  Pop $0
  Sleep 500
!macroend

; Extrai ao lado e troca por renomeação: funciona com o arquivo em uso e, se faltar energia,
; não deixa um programa pela metade. O serviço apaga os ".antigo" quando inicia.
!macro Replace NAME
  File "/oname=${NAME}.novo" "stage\${NAME}"
  Delete "$INSTDIR\${NAME}.antigo"
  ClearErrors
  Rename "$INSTDIR\${NAME}" "$INSTDIR\${NAME}.antigo"
  ClearErrors
  Rename "$INSTDIR\${NAME}.novo" "$INSTDIR\${NAME}"
  ${If} ${Errors}
    Delete "$INSTDIR\${NAME}.novo"
    ${IfNot} ${FileExists} "$INSTDIR\${NAME}"
      Rename "$INSTDIR\${NAME}.antigo" "$INSTDIR\${NAME}"
    ${EndIf}
    MessageBox MB_ICONSTOP "Não foi possível gravar ${NAME}. Reinicie o computador e tente de novo." /SD IDOK
    SetErrorLevel 5
    Abort
  ${EndIf}
  Delete "$INSTDIR\${NAME}.antigo"
!macroend

Section "BuscaLogo DNS"
  ${DisableX64FSRedirection}
  SetRegView 64
  SetShellVarContext all

  DetailPrint "Parando versão anterior, se houver..."
  ${If} $Updating == "1"
    ; O ícone da bandeja segue aberto e troca de versão sozinho.
    nsExec::Exec '"$SYSDIR\net.exe" stop ${SERVICE}'
    Pop $0
    Sleep 500
  ${Else}
    !insertmacro StopRunning
  ${EndIf}

  SetOutPath "$INSTDIR"
  !insertmacro Replace "${EXE}"
  !insertmacro Replace "yggdrasil.exe"
  !insertmacro Replace "wintun.dll"
  WriteUninstaller "$INSTDIR\desinstalar.exe"

  WriteRegStr HKLM "${ARP}" "DisplayName" "${PRODUCT}"
  WriteRegStr HKLM "${ARP}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${ARP}" "Publisher" "BuscaLogo"
  WriteRegStr HKLM "${ARP}" "URLInfoAbout" "https://buscalogo.com"
  WriteRegStr HKLM "${ARP}" "DisplayIcon" "$INSTDIR\${EXE}"
  WriteRegStr HKLM "${ARP}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${ARP}" "UninstallString" '"$INSTDIR\desinstalar.exe"'
  WriteRegStr HKLM "${ARP}" "QuietUninstallString" '"$INSTDIR\desinstalar.exe" /S'
  WriteRegDWORD HKLM "${ARP}" "NoModify" 1
  WriteRegDWORD HKLM "${ARP}" "NoRepair" 1
  SectionGetSize 0 $0
  WriteRegDWORD HKLM "${ARP}" "EstimatedSize" $0

  DetailPrint "Configurando DNS, certificado e serviço..."
  ${If} $Updating == "1"
    nsExec::ExecToLog '"$INSTDIR\${EXE}" -system-setup -update'
  ${Else}
    nsExec::ExecToLog '"$INSTDIR\${EXE}" -system-setup'
  ${EndIf}
  Pop $0
  ${If} $0 != 0
  ${AndIf} $Updating == "1"
    ; Não desinstala: quem chamou devolve a versão anterior, com a configuração da pessoa.
    SetErrorLevel 4
    Abort
  ${EndIf}
  ${If} $0 != 0
    MessageBox MB_ICONSTOP "Não foi possível configurar a rede BuscaLogo neste computador (código $0). A instalação será desfeita." /SD IDOK
    ExecWait '"$INSTDIR\desinstalar.exe" /S _?=$INSTDIR'
    Delete "$INSTDIR\desinstalar.exe"
    SetOutPath "$TEMP"
    RMDir "$INSTDIR"
    SetErrorLevel 4
    Abort
  ${EndIf}

  CreateShortcut "$SMPROGRAMS\BuscaLogo DNS.lnk" "$INSTDIR\${EXE}" "-panel"
  WriteRegStr HKLM "${RUNKEY}" "BuscaLogoDNS" '"$INSTDIR\${EXE}"'

  ${If} $Updating == "1"
    Return ; a conferência é feita por quem chamou
  ${EndIf}

  DetailPrint "Entrando na rede e conferindo buscalogo.bl..."
  nsExec::Exec '"$INSTDIR\${EXE}" -wait-ready 90s'
  Pop $0
  ${If} $0 == 0
    StrCpy $FinishText "Pronto! Este computador já abre os sites da rede BuscaLogo.$\r$\n$\r$\nSe o navegador já estava aberto, feche e abra de novo.$\r$\n$\r$\nO ícone do BuscaLogo, perto do relógio, mostra se está tudo funcionando."
  ${Else}
    StrCpy $FinishText "A instalação terminou, mas a rede ainda não respondeu. Confira a internet: a conexão continua sendo tentada sozinha.$\r$\n$\r$\nO ícone perto do relógio avisa quando estiver conectado."
  ${EndIf}

  Exec '"$WINDIR\explorer.exe" "$INSTDIR\${EXE}"'
SectionEnd

Section "Uninstall"
  ${DisableX64FSRedirection}
  SetRegView 64
  SetShellVarContext all

  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${EXE} /FI "SERVICES ne ${SERVICE}"'
  Pop $0
  nsExec::ExecToLog '"$INSTDIR\${EXE}" -system-teardown'
  Pop $0
  !insertmacro StopRunning

  DeleteRegValue HKLM "${RUNKEY}" "BuscaLogoDNS"
  DeleteRegKey HKLM "${ARP}"
  Delete "$SMPROGRAMS\BuscaLogo DNS.lnk"
  Delete "$INSTDIR\${EXE}"
  Delete "$INSTDIR\yggdrasil.exe"
  Delete "$INSTDIR\wintun.dll"
  Delete "$INSTDIR\*.antigo*"
  Delete "$INSTDIR\*.novo"
  Delete "$INSTDIR\desinstalar.exe"
  RMDir "$INSTDIR"
  ReadEnvStr $0 "ProgramData"
  ${If} $0 != ""
    RMDir /r "$0\BuscaLogo DNS"
  ${EndIf}
  nsExec::Exec '"$SYSDIR\ipconfig.exe" /flushdns'
  Pop $0
SectionEnd
