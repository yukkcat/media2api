import type { ExampleRequest } from './example-request'

const quote = (value: string) => JSON.stringify(value)

function jsonTemplate(request: Extract<ExampleRequest['body'], { kind: 'json' }>) {
  const payload = structuredClone(request.payload)
  const original = JSON.stringify(payload)
  const images = (request.inlineImages ?? []).map((image, index) => {
    let token = `__MEDIA2API_IMAGE_${index + 1}_BASE64__`
    while (original.includes(token)) token = `_${token}`
    let parent: unknown = payload
    for (const part of image.path.slice(0, -1)) parent = (parent as Record<string | number, unknown>)[part]
    ;(parent as Record<string | number, unknown>)[image.path.at(-1)!] = token
    return { ...image, token, variable: `image${index + 1}` }
  })
  return { json: JSON.stringify(payload, null, 2), images }
}

function headers(request: ExampleRequest) {
  return Object.entries(request.headers).filter(([name]) => name.toLowerCase() !== 'content-type')
}

const goRaw = (value: string) => `\`${value.replaceAll('`', '` + "`" + `')}\``

export function renderGoExample(request: ExampleRequest): string {
  const multipart = request.body.kind === 'multipart'
  const imports = new Set(['fmt', 'io', 'net/http', 'os', 'time'])
  const setup: string[] = []
  let body = 'nil'
  let contentType = ''
  if (request.body.kind === 'json') {
    const template = jsonTemplate(request.body)
    imports.add('strings')
    if (template.images.length) imports.add('encoding/base64')
    for (const image of template.images) {
      setup.push(`\t${image.variable}, err := os.ReadFile(${quote(image.file)})`, '\tif err != nil { return err }')
    }
    setup.push(`\tpayload := ${goRaw(template.json)}`)
    for (const image of template.images) {
      setup.push(`\tpayload = strings.ReplaceAll(payload, ${quote(quote(image.token))}, ${quote('"')} + base64.StdEncoding.EncodeToString(${image.variable}) + ${quote('"')})`)
    }
    body = 'strings.NewReader(payload)'
    contentType = '"application/json"'
  } else if (request.body.kind === 'multipart') {
    imports.add('bytes')
    imports.add('strings')
    imports.add('mime/multipart')
    imports.add('net/textproto')
    imports.add('path/filepath')
    // File errors must happen before an HTTP request can be sent.
    request.body.files.forEach((file, index) => setup.push(`\timage${index + 1}, err := os.ReadFile(${quote(file.file)})`, '\tif err != nil { return err }'))
    setup.push('\tvar body bytes.Buffer', '\twriter := multipart.NewWriter(&body)')
    for (const [name, value] of Object.entries(request.body.fields)) {
      setup.push(`\tif err := writer.WriteField(${quote(name)}, ${quote(String(value))}); err != nil { return err }`)
    }
    request.body.files.forEach((file, index) => setup.push(`\tif err := addFile(writer, ${quote(file.field)}, ${quote(file.file)}, ${quote(file.mimeType)}, image${index + 1}); err != nil { return err }`))
    setup.push('\tif err := writer.Close(); err != nil { return err }')
    body = '&body'
    contentType = 'writer.FormDataContentType()'
  }
  return `// Go 1.21+ · save as main.go, then run: go run main.go
package main

import (
${[...imports].sort().map(name => `\t${quote(name)}`).join('\n')}
)

func main() {
\tif err := run(); err != nil {
\t\tfmt.Fprintln(os.Stderr, err)
\t\tos.Exit(1)
\t}
}

func run() error {
${setup.join('\n')}

\treq, err := http.NewRequest(${quote(request.method ?? 'POST')}, ${quote(request.endpoint)}, ${body})
\tif err != nil { return err }
${contentType ? `\treq.Header.Set("Content-Type", ${contentType})\n` : ''}\
${headers(request).map(([name, value]) => `\treq.Header.Set(${quote(name)}, ${quote(value)})`).join('\n')}
\tclient := &http.Client{Timeout: 300 * time.Second}
\tres, err := client.Do(req)
\tif err != nil { return err }
\tdefer res.Body.Close()
\tresponse, err := io.ReadAll(res.Body)
\tif err != nil { return err }
\tif res.StatusCode < 200 || res.StatusCode >= 300 {
\t\treturn fmt.Errorf("HTTP %d: %s", res.StatusCode, response)
\t}
\t_, err = os.Stdout.Write(response)
\treturn err
}${multipart ? `

func addFile(writer *multipart.Writer, field, filename, contentType string, data []byte) error {
\theader := make(textproto.MIMEHeader)
\tescape := strings.NewReplacer(${quote('\\')}, ${quote('\\\\')}, ${quote('"')}, ${quote('\\"')}, ${quote('\r')}, "", ${quote('\n')}, "")
\theader.Set("Content-Disposition", fmt.Sprintf(${quote('form-data; name="%s"; filename="%s"')}, escape.Replace(field), escape.Replace(filepath.Base(filename))))
\theader.Set("Content-Type", contentType)
\tpart, err := writer.CreatePart(header)
\tif err != nil { return err }
\t_, err = part.Write(data)
\treturn err
}` : ''}`
}

function javaTextBlock(value: string) {
  return `"""\n${value.replaceAll('\\', '\\\\').replaceAll('"""', '\\"""').split('\n').map(line => `            ${line}`).join('\n')}\n            """`
}

export function renderJavaExample(request: ExampleRequest): string {
  const multipart = request.body.kind === 'multipart'
  const imports = new Set(['java.io.IOException', 'java.net.URI', 'java.net.http.HttpClient', 'java.net.http.HttpRequest', 'java.net.http.HttpResponse', 'java.nio.charset.StandardCharsets', 'java.time.Duration'])
  const setup: string[] = []
  let body = 'HttpRequest.BodyPublishers.noBody()'
  let contentType = ''
  if (request.body.kind === 'json') {
    const template = jsonTemplate(request.body)
    if (template.images.length) {
      imports.add('java.nio.file.Files')
      imports.add('java.nio.file.Path')
      imports.add('java.util.Base64')
    }
    for (const image of template.images) {
      setup.push(`        String ${image.variable} = Base64.getEncoder().encodeToString(Files.readAllBytes(Path.of(${quote(image.file)})));`)
    }
    setup.push(`        String payload = ${javaTextBlock(template.json)};`)
    for (const image of template.images) {
      setup.push(`        payload = payload.replace(${quote(quote(image.token))}, ${quote('"')} + ${image.variable} + ${quote('"')});`)
    }
    body = 'HttpRequest.BodyPublishers.ofString(payload, StandardCharsets.UTF_8)'
    contentType = '"application/json"'
  } else if (request.body.kind === 'multipart') {
    imports.add('java.io.ByteArrayOutputStream')
    imports.add('java.nio.file.Files')
    imports.add('java.nio.file.Path')
    imports.add('java.util.UUID')
    request.body.files.forEach((file, index) => setup.push(`        byte[] image${index + 1} = Files.readAllBytes(Path.of(${quote(file.file)}));`))
    setup.push('        String boundary = "----Media2API" + UUID.randomUUID();', '        var body = new ByteArrayOutputStream();')
    for (const [name, value] of Object.entries(request.body.fields)) {
      setup.push(`        writeField(body, boundary, ${quote(name)}, ${quote(String(value))});`)
    }
    request.body.files.forEach((file, index) => setup.push(`        writeFile(body, boundary, ${quote(file.field)}, Path.of(${quote(file.file)}).getFileName().toString(), ${quote(file.mimeType)}, image${index + 1});`))
    setup.push('        body.write(("--" + boundary + "--\\r\\n").getBytes(StandardCharsets.UTF_8));')
    body = 'HttpRequest.BodyPublishers.ofByteArray(body.toByteArray())'
    contentType = '"multipart/form-data; boundary=" + boundary'
  }
  return `// Java 17+ · save as Main.java, then run: java Main.java
${[...imports].sort().map(name => `import ${name};`).join('\n')}

public class Main {
    public static void main(String[] args) throws Exception {
${setup.join('\n')}

        var request = HttpRequest.newBuilder(URI.create(${quote(request.endpoint)}))
            .timeout(Duration.ofSeconds(300))
${contentType ? `            .header("Content-Type", ${contentType})\n` : ''}\
${headers(request).map(([name, value]) => `            .header(${quote(name)}, ${quote(value)})`).join('\n')}
            .method(${quote(request.method ?? 'POST')}, ${body})
            .build();
        var client = HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(30)).build();
        var response = client.send(request, HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
        if (response.statusCode() < 200 || response.statusCode() >= 300) {
            throw new IOException("HTTP " + response.statusCode() + ": " + response.body());
        }
        System.out.println(response.body());
    }${multipart ? `

    private static String quotePart(String value) {
        return ${quote('"')} + value.replace(${quote('\\')}, ${quote('\\\\')}).replace(${quote('"')}, ${quote('\\"')}).replace(${quote('\r')}, "").replace(${quote('\n')}, "") + ${quote('"')};
    }

    private static void writeField(ByteArrayOutputStream body, String boundary, String name, String value) throws IOException {
        String part = "--" + boundary + "\\r\\nContent-Disposition: form-data; name=" + quotePart(name)
            + "\\r\\n\\r\\n" + value + "\\r\\n";
        body.write(part.getBytes(StandardCharsets.UTF_8));
    }

    private static void writeFile(ByteArrayOutputStream body, String boundary, String name, String filename, String mimeType, byte[] data) throws IOException {
        String part = "--" + boundary + "\\r\\nContent-Disposition: form-data; name=" + quotePart(name)
            + "; filename=" + quotePart(filename) + "\\r\\nContent-Type: " + mimeType + "\\r\\n\\r\\n";
        body.write(part.getBytes(StandardCharsets.UTF_8));
        body.write(data);
        body.write("\\r\\n".getBytes(StandardCharsets.UTF_8));
    }` : ''}
}`
}

function csharpTextBlock(value: string) {
  const longestQuoteRun = Math.max(2, ...[...value.matchAll(/"+/g)].map(match => match[0].length))
  const delimiter = '"'.repeat(longestQuoteRun + 1)
  return `${delimiter}\n${value}\n${delimiter}`
}

export function renderCSharpExample(request: ExampleRequest): string {
  const setup: string[] = []
  if (request.body.kind === 'json') {
    const template = jsonTemplate(request.body)
    for (const image of template.images) {
      setup.push(`var ${image.variable} = Convert.ToBase64String(await File.ReadAllBytesAsync(${quote(image.file)}));`)
    }
    setup.push(`var payload = ${csharpTextBlock(template.json)};`)
    for (const image of template.images) {
      setup.push(`payload = payload.Replace(${quote(quote(image.token))}, ${quote('"')} + ${image.variable} + ${quote('"')});`)
    }
    setup.push('using var content = new StringContent(payload, Encoding.UTF8, "application/json");')
  } else if (request.body.kind === 'multipart') {
    request.body.files.forEach((file, index) => setup.push(`var image${index + 1} = await File.ReadAllBytesAsync(${quote(file.file)});`))
    setup.push('using var content = new MultipartFormDataContent();')
    for (const [name, value] of Object.entries(request.body.fields)) {
      setup.push(`content.Add(new StringContent(${quote(String(value))}), ${quote(name)});`)
    }
    request.body.files.forEach((file, index) => setup.push(`var file${index + 1} = new ByteArrayContent(image${index + 1});`, `file${index + 1}.Headers.ContentType = new MediaTypeHeaderValue(${quote(file.mimeType)});`, `content.Add(file${index + 1}, ${quote(file.field)}, Path.GetFileName(${quote(file.file)}));`))
  }
  return `// .NET 8+ · dotnet new console -n ImageExample
// Replace ImageExample/Program.cs with this code, then: dotnet run --project ImageExample
using System;
using System.IO;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text;

${setup.join('\n')}

using var request = new HttpRequestMessage(new HttpMethod(${quote(request.method ?? 'POST')}), ${quote(request.endpoint)})${request.body.kind === 'none' ? ';' : ' {\n    Content = content,\n};'}
${headers(request).map(([name, value]) => `request.Headers.Add(${quote(name)}, ${quote(value)});`).join('\n')}
using var client = new HttpClient { Timeout = TimeSpan.FromSeconds(300) };
using var response = await client.SendAsync(request);
var responseBody = await response.Content.ReadAsStringAsync();
if (!response.IsSuccessStatusCode) {
    throw new HttpRequestException($"HTTP {(int)response.StatusCode}: {responseBody}");
}
Console.WriteLine(responseBody);`
}
