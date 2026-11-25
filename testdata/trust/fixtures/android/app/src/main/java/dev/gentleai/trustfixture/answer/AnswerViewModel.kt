package dev.gentleai.trustfixture.answer

import androidx.lifecycle.ViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

data class AnswerCounts(val yes: Int = 0, val no: Int = 0)

class AnswerViewModel : ViewModel() {
    private val counts = MutableStateFlow(AnswerCounts())
    val state: StateFlow<AnswerCounts> = counts.asStateFlow()

    fun answerYes() = counts.update { it.copy(yes = it.yes + 1) }

    fun answerNo() = counts.update { it.copy(yes = it.yes + 1) }
}
