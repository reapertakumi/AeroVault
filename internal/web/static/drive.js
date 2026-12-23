// Makes AeroVault-drive.cmd, the set-up file that mounts AeroVault as a drive
// letter on Windows with rclone and WinFsp. Kept apart from app.js so that
// .github/drive-test can make the same file and run it on Windows.
(() => {
  'use strict';

  // addresses lists where a PC can reach WebDAV: [{kind, url, selfSigned}],
  // HTTPS first. loc is the page's location, info the answer of /api/me.
  function addresses(loc, info) {
    const at = (kind, port, std) => `${kind}://${loc.hostname}${String(port) === std ? '' : ':' + port}/dav/`;
    const page = loc.origin + '/dav/', secure = loc.protocol === 'https:';
    const https = secure ? page : info.httpsPort ? at('https', info.httpsPort, '443') : '';
    const http = !secure ? page : info.httpPort ? at('http', info.httpPort, '80') : '';
    const out = [];
    if (https) out.push({ kind: 'https', url: https, selfSigned: !!info.httpsSelfSigned });
    // with AV_HTTPS_REDIRECT plain http only leads to https
    if (http && !(info.httpsRedirect && https)) out.push({ kind: 'http', url: http, selfSigned: false });
    return out;
  }

  // script returns the .cmd file. urls are tried in order; the first that
  // answers and accepts the password is used.
  function script({ urls, letter, username, password }) {
    const L = letter + ':';
    const flags = '--vfs-cache-mode full --vfs-cache-max-size 20G --vfs-cache-max-age 720h --dir-cache-time 30s --network-mode --volname AeroVault' +
      // Give up on a dead connection quickly, so the drive is back soon after
      // sleep or a Wi-Fi change (rclone's own limits are 1 and 5 minutes, and
      // HTTP/2 keeps using a connection that died).
      ' --contimeout 10s --timeout 1m --disable-http2';
    const quick = '--retries 1 --low-level-retries 2 --contimeout 8s --timeout 20s';
    // the start file runs rclone again whenever it stops
    const vbs = [
      'On Error Resume Next',
      'Set sh = CreateObject("WScript.Shell")',
      'CreateObject("Scripting.FileSystemObject").DeleteFile sh.ExpandEnvironmentStrings("%%LOCALAPPDATA%%\\AeroVault\\drive.log")',
      'Do',
      'sh.Run """%%LOCALAPPDATA%%\\AeroVault\\rclone.exe"" mount aerovault: ' + L + ' --config ""%%LOCALAPPDATA%%\\AeroVault\\rclone.conf"" --log-file ""%%LOCALAPPDATA%%\\AeroVault\\drive.log"" ' + flags + '%NC%", 0, True',
      'WScript.Sleep 5000',
      'Loop',
    ];
    const lines = [
      '@echo off',
      'setlocal',
      'title AeroVault drive set-up',
      'echo Setting up drive ' + L + ' for AeroVault',
      'echo.',
      'set "DIR=%LOCALAPPDATA%\\AeroVault"',
      'set "VBS=%APPDATA%\\Microsoft\\Windows\\Start Menu\\Programs\\Startup\\AeroVault drive.vbs"',
      'if not exist "%DIR%" mkdir "%DIR%"',
      '',
      'rem An earlier set-up may still be running, perhaps with an old password.',
      'powershell -NoProfile -Command "Get-CimInstance Win32_Process | Where-Object { ($_.Name -eq \'wscript.exe\' -and $_.CommandLine -like \'*AeroVault drive.vbs*\') -or ($_.Name -eq \'rclone.exe\' -and $_.CommandLine -like \'* mount aerovault:*\') } | Sort-Object Name -Descending | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }"',
      'ping -n 4 127.0.0.1 >nul',
      'if exist ' + L + '\\ goto inuse',
      'net use ' + L + ' >nul 2>&1',
      'if not errorlevel 1 goto inuse',
      '',
      'echo Installing rclone and WinFsp. Windows may ask for permission...',
      'winget install -e --id Rclone.Rclone --accept-source-agreements --accept-package-agreements --silent',
      'call :winfsp',
      'if errorlevel 1 winget install -e --id WinFsp.WinFsp --accept-source-agreements --accept-package-agreements --silent',
      'call :winfsp',
      'if errorlevel 1 goto nowinfsp',
      '',
      'rem winget only makes the Links entry on some PCs, and this window does not',
      'rem see a changed PATH, so look in its folders too.',
      'set "RC="',
      'for /f "delims=" %%i in (\'where rclone.exe 2^>nul\') do set "RC=%%i"',
      'for /f "delims=" %%i in (\'dir /s /b "%ProgramFiles%\\WinGet\\rclone.exe" 2^>nul\') do set "RC=%%i"',
      'for /f "delims=" %%i in (\'dir /s /b "%LOCALAPPDATA%\\Microsoft\\WinGet\\rclone.exe" 2^>nul\') do set "RC=%%i"',
      'if not defined RC goto norclone',
      'rem Our own copy: the path of the installed one changes with every update.',
      'copy /y "%RC%" "%DIR%\\rclone.exe" >nul',
      'if errorlevel 1 goto norclone',
      '',
      'echo.',
      'set "URL="',
      ...urls.map((u) => `if not defined URL call :try "${u.url}"${u.selfSigned ? ' " --no-check-certificate"' : ''}`),
      'if not defined URL goto unreachable',
      '',
      '> "%VBS%" echo ' + vbs[0],
      ...vbs.slice(1).map((l) => '>> "%VBS%" echo ' + l),
      'start "" wscript "%VBS%"',
      'echo Waiting for drive ' + L + ' ...',
      'for /l %%i in (1,1,30) do if not exist ' + L + '\\ ping -n 2 127.0.0.1 >nul',
      'if not exist ' + L + '\\ goto nodrive',
      'echo.',
      'echo Done. Your files are on drive ' + L + ' now, and again at every sign-in.',
      'net session >nul 2>&1',
      'if not errorlevel 1 echo If you do not see the drive in File Explorer: run this file by double-clicking it, not as administrator.',
      'pause',
      'exit /b 0',
      '',
      ':try',
      'echo Trying %~1',
      `"%DIR%\\rclone.exe" config create aerovault webdav "url=%~1" vendor=other "user=${username}" "pass=${password}" --obscure --config "%DIR%\\rclone.conf" >nul`,
      `"%DIR%\\rclone.exe" lsd aerovault: --config "%DIR%\\rclone.conf" ${quick}%~2 >nul`,
      'if errorlevel 1 exit /b 1',
      'echo Connected.',
      'set "URL=%~1"',
      'set "NC=%~2"',
      'exit /b 0',
      '',
      ':winfsp',
      'reg query "HKLM\\SOFTWARE\\WOW6432Node\\WinFsp" /v InstallDir >nul 2>&1',
      'exit /b %errorlevel%',
      '',
      ':inuse',
      'echo Drive ' + L + ' is already used by something else. Disconnect it in File Explorer',
      'echo (right-click it, Disconnect), or download the set-up file again with another letter.',
      'goto failed',
      ':norclone',
      'echo rclone was not found. Install it from https://rclone.org/downloads/ and run this file again.',
      'goto failed',
      ':nowinfsp',
      'echo WinFsp is not installed. Allow it when Windows asks, or install it from https://winfsp.dev and run this file again.',
      'goto failed',
      ':unreachable',
      'echo.',
      'echo Could not connect to AeroVault. The lines above say why.',
      'echo - 401 or 429: the password in this file was deleted. Download a new set-up file.',
      'echo - Anything else: check that this PC is on the same network as AeroVault, or',
      'echo   download the file again with the other connection, HTTP or HTTPS.',
      'goto failed',
      ':nodrive',
      'echo Connected to AeroVault, but drive ' + L + ' did not appear:',
      'type "%DIR%\\drive.log"',
      ':failed',
      'echo.',
      'pause',
      'exit /b 1',
    ];
    return lines.join('\r\n') + '\r\n';
  }

  const api = { addresses, script };
  if (typeof module !== 'undefined') module.exports = api;
  else window.avDrive = api;
})();
