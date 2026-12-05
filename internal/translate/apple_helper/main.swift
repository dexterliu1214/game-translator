import Foundation
import NaturalLanguage
import Translation

struct HelperRequest: Codable, Sendable {
    let id: Int
    let cmd: String
    let source: String
    let target: String
    let texts: [String]?
}

struct HelperResponse: Codable, Sendable {
    let id: Int
    let status: String?
    let partial: Bool?
    let done: Bool?
    let index: Int?
    let text: String?
    let translations: [String]?
    let error: String?
    let errorCode: String?
}

actor OutputWriter {
    private let encoder = JSONEncoder()

    func write(_ resp: HelperResponse) {
        if let data = try? encoder.encode(resp), let str = String(data: data, encoding: .utf8) {
            print(str)
            fflush(stdout)
        }
    }
}

enum HelperError: Error {
    case notInstalled(source: String, target: String)
    case unsupported(source: String, target: String)
}

@available(macOS 26.0, *)
actor TranslationWorker {
    private var sessions: [String: TranslationSession] = [:]
    private let availability = LanguageAvailability()

    private func makeLanguage(_ code: String) -> Locale.Language {
        Locale.Language(identifier: code)
    }

    func check(source: String, target: String) async -> String {
        if source == "auto" {
            return "auto"
        }
        if source == target {
            return "installed"
        }
        let status = await availability.status(from: makeLanguage(source), to: makeLanguage(target))
        switch status {
        case .installed:
            return "installed"
        case .supported:
            return "supported"
        case .unsupported:
            return "unsupported"
        @unknown default:
            return "unsupported"
        }
    }

    func getSession(source: String, target: String) async throws -> TranslationSession {
        let key = "\(source)->\(target)"
        if let existing = sessions[key] {
            return existing
        }
        let srcLang = makeLanguage(source)
        let dstLang = makeLanguage(target)
        let status = await availability.status(from: srcLang, to: dstLang)
        switch status {
        case .installed:
            let session = TranslationSession(installedSource: srcLang, target: dstLang)
            sessions[key] = session
            return session
        case .supported:
            throw HelperError.notInstalled(source: source, target: target)
        case .unsupported:
            throw HelperError.unsupported(source: source, target: target)
        @unknown default:
            throw HelperError.unsupported(source: source, target: target)
        }
    }

    nonisolated func detectLanguage(_ text: String, fallback: String = "en") -> String {
        let recognizer = NLLanguageRecognizer()
        recognizer.processString(text)
        guard let lang = recognizer.dominantLanguage else {
            return fallback
        }
        switch lang {
        case .simplifiedChinese: return "zh-Hans"
        case .traditionalChinese: return "zh-Hant"
        case .japanese: return "ja"
        case .korean: return "ko"
        case .english: return "en"
        case .french: return "fr"
        case .german: return "de"
        case .spanish: return "es"
        default: return lang.rawValue
        }
    }

    func translateBatch(source: String, target: String, texts: [String]) async throws -> [String] {
        var output = texts
        try await translateStream(source: source, target: target, texts: texts) { idx, translated in
            if idx >= 0 && idx < output.count {
                output[idx] = translated
            }
        }
        return output
    }

    func translateStream(
        source: String,
        target: String,
        texts: [String],
        onItem: @Sendable (Int, String) async -> Void
    ) async throws {
        if texts.isEmpty {
            return
        }

        if source != "auto" {
            if source == target {
                for (idx, t) in texts.enumerated() {
                    await onItem(idx, t)
                }
                return
            }
            let session = try await getSession(source: source, target: target)
            let requests = texts.enumerated().map { idx, text in
                TranslationSession.Request(sourceText: text, clientIdentifier: String(idx))
            }
            for try await resp in session.translate(batch: requests) {
                if Task.isCancelled { break }
                if let cid = resp.clientIdentifier, let idx = Int(cid) {
                    await onItem(idx, resp.targetText)
                }
            }
            return
        }

        // Auto-detect source language per block while preserving original order.
        var groups: [String: [(Int, String)]] = [:]
        var groupOrder: [String] = []
        for (idx, text) in texts.enumerated() {
            let detected = detectLanguage(text)
            if detected == target {
                await onItem(idx, text)
                continue
            }
            if groups[detected] == nil {
                groupOrder.append(detected)
            }
            groups[detected, default: []].append((idx, text))
        }

        var missingPacks: [String] = []
        for srcCode in groupOrder {
            if Task.isCancelled { break }
            guard let items = groups[srcCode] else { continue }
            do {
                let session = try await getSession(source: srcCode, target: target)
                let requests = items.map { (origIdx, text) in
                    TranslationSession.Request(sourceText: text, clientIdentifier: String(origIdx))
                }
                for try await resp in session.translate(batch: requests) {
                    if Task.isCancelled { break }
                    if let cid = resp.clientIdentifier, let origIdx = Int(cid) {
                        await onItem(origIdx, resp.targetText)
                    }
                }
            } catch HelperError.notInstalled(let s, let t) {
                missingPacks.append("\(s)→\(t)")
            } catch HelperError.unsupported {
                // Keep original text for unsupported auto-detected snippets.
            }
        }

        if !missingPacks.isEmpty && groupOrder.count == missingPacks.count {
            throw HelperError.notInstalled(source: missingPacks.joined(separator: ", "), target: target)
        }
    }
}

@main
struct TranslatorHelperApp {
    static func main() async {
        setbuf(stdout, nil)

        guard #available(macOS 26.0, *) else {
            fputs("Error: requires macOS 26.0 or newer for headless Apple Translation\n", stderr)
            exit(1)
        }

        let worker = TranslationWorker()
        let writer = OutputWriter()
        let decoder = JSONDecoder()

        var activeStreamTask: Task<Void, Never>? = nil

        do {
            for try await line in FileHandle.standardInput.bytes.lines {
                if line.isEmpty { continue }
                guard let data = line.data(using: .utf8),
                      let req = try? decoder.decode(HelperRequest.self, from: data) else {
                    await writer.write(HelperResponse(
                        id: 0, status: nil, partial: nil, done: true, index: nil, text: nil,
                        translations: nil, error: "invalid JSON request", errorCode: "bad_request"
                    ))
                    continue
                }

                if req.cmd == "quit" {
                    activeStreamTask?.cancel()
                    break
                }

                if req.cmd == "cancel" {
                    activeStreamTask?.cancel()
                    activeStreamTask = nil
                    continue
                }

                switch req.cmd {
                case "check":
                    let status = await worker.check(source: req.source, target: req.target)
                    await writer.write(HelperResponse(
                        id: req.id, status: status, partial: nil, done: true, index: nil, text: nil,
                        translations: nil, error: nil, errorCode: nil
                    ))

                case "translate":
                    do {
                        let results = try await worker.translateBatch(
                            source: req.source, target: req.target, texts: req.texts ?? []
                        )
                        await writer.write(HelperResponse(
                            id: req.id, status: "ok", partial: nil, done: true, index: nil, text: nil,
                            translations: results, error: nil, errorCode: nil
                        ))
                    } catch HelperError.notInstalled(let src, let dst) {
                        await writer.write(HelperResponse(
                            id: req.id, status: nil, partial: nil, done: true, index: nil, text: nil,
                            translations: nil,
                            error: "尚未下載系統離線翻譯包（\(src) → \(dst)），請至「系統設定 → 一般 → 語言與地區 → 翻譯語言」下載",
                            errorCode: "not_installed"
                        ))
                    } catch HelperError.unsupported(let src, let dst) {
                        await writer.write(HelperResponse(
                            id: req.id, status: nil, partial: nil, done: true, index: nil, text: nil,
                            translations: nil,
                            error: "macOS 系統不支援此語言組合（\(src) → \(dst)）",
                            errorCode: "unsupported"
                        ))
                    } catch {
                        await writer.write(HelperResponse(
                            id: req.id, status: nil, partial: nil, done: true, index: nil, text: nil,
                            translations: nil, error: error.localizedDescription, errorCode: "translation_failed"
                        ))
                    }

                case "translate_stream":
                    activeStreamTask?.cancel()
                    let reqID = req.id
                    let src = req.source
                    let dst = req.target
                    let texts = req.texts ?? []

                    activeStreamTask = Task {
                        do {
                            try await worker.translateStream(source: src, target: dst, texts: texts) { idx, translated in
                                if Task.isCancelled { return }
                                await writer.write(HelperResponse(
                                    id: reqID, status: nil, partial: true, done: false,
                                    index: idx, text: translated,
                                    translations: nil, error: nil, errorCode: nil
                                ))
                            }
                            await writer.write(HelperResponse(
                                id: reqID, status: "ok", partial: false, done: true,
                                index: nil, text: nil, translations: nil, error: nil, errorCode: nil
                            ))
                        } catch HelperError.notInstalled(let s, let d) {
                            await writer.write(HelperResponse(
                                id: reqID, status: nil, partial: false, done: true, index: nil, text: nil,
                                translations: nil,
                                error: "尚未下載系統離線翻譯包（\(s) → \(d)），請至「系統設定 → 一般 → 語言與地區 → 翻譯語言」下載",
                                errorCode: "not_installed"
                            ))
                        } catch HelperError.unsupported(let s, let d) {
                            await writer.write(HelperResponse(
                                id: reqID, status: nil, partial: false, done: true, index: nil, text: nil,
                                translations: nil,
                                error: "macOS 系統不支援此語言組合（\(s) → \(d)）",
                                errorCode: "unsupported"
                            ))
                        } catch is CancellationError {
                            await writer.write(HelperResponse(
                                id: reqID, status: "cancelled", partial: false, done: true,
                                index: nil, text: nil, translations: nil, error: nil, errorCode: nil
                            ))
                        } catch {
                            await writer.write(HelperResponse(
                                id: reqID, status: nil, partial: false, done: true, index: nil, text: nil,
                                translations: nil, error: error.localizedDescription, errorCode: "translation_failed"
                            ))
                        }
                    }

                default:
                    await writer.write(HelperResponse(
                        id: req.id, status: nil, partial: nil, done: true, index: nil, text: nil,
                        translations: nil, error: "unknown cmd: \(req.cmd)", errorCode: "unknown_cmd"
                    ))
                }
            }
        } catch {
            // EOF or stdin closed.
        }
    }
}
